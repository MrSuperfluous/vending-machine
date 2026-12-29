package adapters

import "context"

type MockPayment struct{}

func (MockPayment) Authorize(ctx context.Context, _ string, _ int64) error {
	return ctx.Err()
}

func (MockPayment) Capture(ctx context.Context, _ string) error {
	return ctx.Err()
}

func (MockPayment) Void(ctx context.Context, _ string) error {
	return ctx.Err()
}
