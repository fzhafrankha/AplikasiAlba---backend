// Package reqctx carries request metadata (id, ip, user agent) for audit logging and token records.
package reqctx

import "context"

type Meta struct {
	RequestID string
	IP        string
	UserAgent string
}

type ctxKey struct{}

func With(ctx context.Context, m Meta) context.Context { return context.WithValue(ctx, ctxKey{}, m) }

func From(ctx context.Context) Meta {
	m, _ := ctx.Value(ctxKey{}).(Meta)
	return m
}
