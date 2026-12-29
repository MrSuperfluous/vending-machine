package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"vending/internal/domain"
)

type PendingApprovals struct {
	Actions []domain.EvaluationAction `json:"actions"`
}

func (s *Service) PendingApprovals(ctx context.Context) (PendingApprovals, error) {
	var result PendingApprovals
	err := s.store.Read(ctx, func(tx Repository) error {
		var err error
		result.Actions, err = tx.PendingActions(ctx)
		return err
	})
	return result, err
}

func (s *Service) DecideProcurement(ctx context.Context, id, key string, approve bool) (domain.EvaluationAction, error) {
	var result domain.EvaluationAction
	if err := validateKey(key); err != nil {
		return result, err
	}
	hash, err := hashRequest(struct {
		ID      string
		Approve bool
	}{id, approve})
	if err != nil {
		return result, err
	}
	started := time.Now()
	var order OrderView
	err = s.store.Write(ctx, func(tx Repository) error {
		previous, err := tx.ActionByDecisionKey(ctx, key)
		switch {
		case err == nil && previous.DecisionHash == hash:
			result = previous
			return nil
		case err == nil:
			return domain.NewError("idempotency_conflict", "Idempotency-Key was already used with a different decision")
		case !errors.Is(err, domain.ErrNotFound):
			return fmt.Errorf("read procurement decision: %w", err)
		}

		result, order, err = s.commitProcurementDecision(ctx, tx, id, key, hash, approve)
		return err
	})
	if err == nil && order.RunID != "" {
		s.evaluationPublished(ctx, "order_placed", order.ID, order.RunID, started)
	}
	return result, err
}

func (s *Service) commitProcurementDecision(ctx context.Context, tx Repository, id, key, hash string, approve bool) (domain.EvaluationAction, OrderView, error) {
	var order OrderView
	action, err := tx.Action(ctx, id)
	if err != nil {
		return action, order, err
	}
	if action.Kind != domain.ActionProcurement || action.Status != domain.ActionAwaitingApproval {
		return action, order, domain.NewError("approval_decided", "The procurement proposal is no longer awaiting approval")
	}
	now := s.now().UTC()
	action.DecisionKey, action.DecisionHash, action.UpdatedAt = key, hash, now
	action.Status = domain.ActionRejected
	var issues []domain.ValidationIssue
	if approve {
		order, issues, err = s.approveOrder(ctx, tx, action, now)
		if err != nil {
			return action, order, err
		}
		if len(issues) == 0 {
			action.Status, action.OrderID = domain.ActionApproved, order.ID
		}
	}
	action.Validation, err = approvalEvidence(action.Validation, action.Status, approve, issues)
	if err != nil {
		return action, order, fmt.Errorf("encode procurement decision evidence: %w", err)
	}
	return action, order, tx.SaveActionDecision(ctx, action)
}

func (s *Service) approveOrder(ctx context.Context, tx Repository, action domain.EvaluationAction, now time.Time) (OrderView, []domain.ValidationIssue, error) {
	var order OrderView
	var proposal domain.ProcurementProposal
	if err := json.Unmarshal(action.Proposed, &proposal); err != nil {
		return order, nil, fmt.Errorf("read validated procurement proposal: %w", err)
	}
	items, err := canonicalOrderItems(proposal.Items)
	if err != nil {
		return order, []domain.ValidationIssue{approvalIssue(err)}, nil
	}
	proposal.Items = items
	slots, err := slotsBySKU(ctx, tx)
	if err != nil {
		return order, nil, err
	}
	pending, err := tx.PendingQty(ctx)
	if err != nil {
		return order, nil, fmt.Errorf("read pending supply for approval: %w", err)
	}
	quote, issues, err := s.reviewProcurementQuote(ctx, proposal, slots, pending, now)
	if len(issues) > 0 || err != nil {
		return order, issues, err
	}
	hash, err := hashRequest(OrderRequest{Items: proposal.Items})
	if err != nil {
		return order, nil, err
	}

	// The internal key cannot be submitted through the public idempotency header.
	key := "evaluation approval " + action.ID
	order, err = s.commitQuotedOrder(ctx, tx, key, hash, quote, now)
	return order, nil, err
}

func (s *Service) reviewProcurementQuote(ctx context.Context, proposal domain.ProcurementProposal,
	slots map[string]domain.Slot, pending map[string]int64, now time.Time) (SupplierQuote, []domain.ValidationIssue, error) {
	var quote SupplierQuote
	basket, err := supplierBasket(proposal.Items, slots, pending)
	if err != nil {
		return quote, []domain.ValidationIssue{approvalIssue(err)}, nil
	}
	quote, err = s.supplier.Quote(ctx, basket, now)
	if err != nil {
		return quote, nil, fmt.Errorf("refresh supplier terms before approval: %w", err)
	}
	if err := ValidateSupplierQuote(&quote, basket, now); err != nil {
		return quote, []domain.ValidationIssue{{Code: "invalid_quote", Message: "The supplier no longer provides a valid quote"}}, nil
	}
	issues := ValidateProcurementPolicy(s.procurementPolicy, proposal.Items, quote, slots)
	if !matchingSupplierTerms(proposal, quote, now) {
		issues = append(issues, domain.ValidationIssue{Code: "supplier_terms_changed", Message: "Supplier prices, freight, lead time, or shelf life changed after evaluation"})
	}
	return quote, issues, nil
}

func matchingSupplierTerms(proposal domain.ProcurementProposal, current SupplierQuote, now time.Time) bool {
	prior := proposal.Quote
	lead := prior.ExpectedDeliveryAt.Sub(proposal.QuotedAt)
	return !proposal.QuotedAt.IsZero() && lead > 0 && current.ExpectedDeliveryAt.Sub(now) <= lead &&
		prior.MerchandiseTotalMinor == current.MerchandiseTotalMinor &&
		prior.DeliveryFeeMinor == current.DeliveryFeeMinor && prior.TotalMinor == current.TotalMinor &&
		current.MinShelfLifeHours >= prior.MinShelfLifeHours &&
		slices.Equal(prior.Items, current.Items)
}

func approvalIssue(err error) domain.ValidationIssue {
	var typed *domain.Error
	if errors.As(err, &typed) {
		return domain.ValidationIssue{Code: typed.Code, Message: typed.Message}
	}
	return domain.ValidationIssue{Code: "approval_validation", Message: "The order can no longer be approved"}
}

func approvalEvidence(evaluation json.RawMessage, status string, approve bool, issues []domain.ValidationIssue) (json.RawMessage, error) {
	return json.Marshal(struct {
		Evaluation json.RawMessage          `json:"evaluation,omitempty"`
		Status     string                   `json:"approval_status"`
		Approved   bool                     `json:"approval_requested"`
		Issues     []domain.ValidationIssue `json:"approval_issues,omitempty"`
	}{evaluation, status, approve, issues})
}
