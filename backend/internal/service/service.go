package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"vending/internal/domain"
)

type Options struct {
	Password          string
	ProviderMode      string
	ProcurementPolicy domain.ProcurementPolicy
	MaintenancePolicy MaintenancePolicy
	MaintenanceFixer  SlotFixer
	Now               func() time.Time
	NewID             func() string
	Wake              func()
	Logger            *slog.Logger
}

type Service struct {
	store             Store
	payment           Payment
	dispenser         Dispenser
	supplier          Supplier
	password          string
	providerMode      string
	procurementPolicy domain.ProcurementPolicy
	maintenancePolicy MaintenancePolicy
	maintenanceFixer  SlotFixer
	now               func() time.Time
	newID             func() string
	wake              func()
	logger            *slog.Logger
}

func New(store Store, payment Payment, dispenser Dispenser, supplier Supplier, options Options) *Service {
	if options.Password == "" {
		options.Password = "2468"
	}
	if options.ProviderMode == "" {
		options.ProviderMode = "groq"
	}
	if options.ProcurementPolicy == (domain.ProcurementPolicy{}) {
		options.ProcurementPolicy = domain.DefaultProcurementPolicy()
	}
	if options.MaintenancePolicy.WindowSize == 0 {
		options.MaintenancePolicy = DefaultMaintenancePolicy()
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.NewID == nil {
		options.NewID = rand.Text
	}
	if options.Wake == nil {
		options.Wake = func() {}
	}

	return &Service{
		store: store, payment: payment, dispenser: dispenser, supplier: supplier,
		password: options.Password, providerMode: options.ProviderMode, procurementPolicy: options.ProcurementPolicy,
		maintenancePolicy: options.MaintenancePolicy, maintenanceFixer: options.MaintenanceFixer,
		now: options.Now, newID: options.NewID, wake: options.Wake, logger: options.Logger,
	}
}

func validateKey(key string) error {
	if len(key) == 0 || len(key) > 128 {
		return domain.NewError("invalid_idempotency_key", "Idempotency-Key must contain 1 to 128 visible ASCII characters")
	}
	for _, char := range key {
		if char < '!' || char > '~' {
			return domain.NewError("invalid_idempotency_key", "Idempotency-Key must contain 1 to 128 visible ASCII characters")
		}
	}
	return nil
}

func hashRequest(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode canonical request: %w", err)
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func replay[T any](savedHash, requestedHash string, savedJSON json.RawMessage) (T, error) {
	var result T
	if savedHash != requestedHash {
		return result, domain.NewError("idempotency_conflict", "Idempotency-Key was already used with a different request")
	}
	if err := json.Unmarshal(savedJSON, &result); err != nil {
		return result, fmt.Errorf("decode saved response: %w", err)
	}
	return result, nil
}

type triggerPayload struct {
	SKUID      string   `json:"sku_id,omitempty"`
	SKUIDs     []string `json:"sku_ids,omitempty"`
	SlotID     string   `json:"slot_id,omitempty"`
	PurchaseID string   `json:"purchase_id,omitempty"`
	OrderID    string   `json:"order_id,omitempty"`
}

func (s *Service) queueRun(ctx context.Context, tx Repository, trigger, resourceID string, payload triggerPayload, now time.Time) (string, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode trigger payload: %w", err)
	}
	run := domain.EvaluationRun{
		ID: s.newID(), TriggerKey: trigger + ":" + resourceID, TriggerType: trigger, TriggerPayload: data,
		Status: domain.RunQueued, ProviderMode: s.providerMode, NextAttemptAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := tx.Queue(ctx, run); err != nil {
		return "", fmt.Errorf("queue %s evaluation: %w", trigger, err)
	}
	return run.ID, nil
}

func (s *Service) evaluationPublished(ctx context.Context, trigger, resourceID, runID string, started time.Time) {
	if s.logger != nil {
		s.logger.InfoContext(ctx, "evaluation_published", "operation", "evaluation.publish", "outcome", "queued",
			"trigger_type", trigger, "trigger_key", trigger+":"+resourceID, "run_id", runID,
			"duration_ms", time.Since(started).Milliseconds())
	}
	s.wake()
}
