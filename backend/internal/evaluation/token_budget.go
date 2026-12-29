package evaluation

import (
	"context"
	"sync"
	"time"
)

const defaultGroqTokensPerMinute = 7500

type tokenReservation struct {
	at     time.Time
	tokens int64
}

type tokenBudget struct {
	mu      sync.Mutex
	limit   int64
	window  time.Duration
	recent  []*tokenReservation
	changed chan struct{}
}

func newTokenBudget(limit int64, window time.Duration) *tokenBudget {
	if limit <= 0 {
		return nil
	}
	return &tokenBudget{limit: limit, window: window, changed: make(chan struct{})}
}

func (b *tokenBudget) reserve(ctx context.Context, estimate int64) (*tokenReservation, time.Duration, error) {
	if b == nil {
		return nil, 0, ctx.Err()
	}
	started := time.Now()
	tokens := min(max(estimate, 1), b.limit)
	waited := false
	for {
		if err := ctx.Err(); err != nil {
			return nil, tokenWait(started, waited), err
		}
		reservation, changed, delay := b.tryReserve(tokens, time.Now())
		if reservation != nil {
			return reservation, tokenWait(started, waited), nil
		}
		waited = true
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, time.Since(started), ctx.Err()
		case <-changed:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func tokenWait(started time.Time, waited bool) time.Duration {
	if waited {
		return time.Since(started)
	}
	return 0
}

func (b *tokenBudget) tryReserve(tokens int64, now time.Time) (*tokenReservation, <-chan struct{}, time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var used int64
	var expiry time.Time
	cutoff := now.Add(-b.window)
	active := b.recent[:0]
	for _, debit := range b.recent {
		if !debit.at.After(cutoff) || debit.tokens == 0 {
			continue
		}
		expires := debit.at.Add(b.window)
		if expiry.IsZero() || expires.Before(expiry) {
			expiry = expires
		}
		used += min(debit.tokens, b.limit-used)
		active = append(active, debit)
	}
	clear(b.recent[len(active):])
	b.recent = active

	if tokens <= b.limit-used {
		debit := &tokenReservation{at: now, tokens: tokens}
		b.recent = append(b.recent, debit)
		return debit, nil, 0
	}
	return nil, b.changed, expiry.Sub(now)
}

func (b *tokenBudget) settle(debit *tokenReservation, actual int64) {
	if debit == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	actual = min(max(actual, 0), b.limit)
	if debit.tokens != actual {
		debit.tokens = actual
		close(b.changed)
		b.changed = make(chan struct{})
	}
}

func (b *tokenBudget) settleUsage(debit *tokenReservation, input, output, cached int64) {
	if debit == nil {
		return
	}
	countedInput := max(0, input) - min(max(0, cached), max(0, input))
	countedOutput := min(max(output, 0), b.limit)
	b.settle(debit, countedOutput+min(countedInput, b.limit-countedOutput))
}
