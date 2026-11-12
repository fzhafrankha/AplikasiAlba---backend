// Package logger configures slog and carries request-scoped attributes through context.
package logger

import (
	"context"
	"log/slog"
	"os"
	"strings"
)

type ctxKey struct{}

func New(env string) *slog.Logger {
	level := slog.LevelInfo
	if env == "development" {
		level = slog.LevelDebug
	}
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level, ReplaceAttr: redact})
	return slog.New(h).With("env", env)
}

var sensitiveKeys = []string{"password", "passport", "token", "authorization", "secret", "otp", "code", "bank_account", "account_number", "refund_account", "destination_account", "cookie"}

// redact removes values whose key looks sensitive so they never reach log storage.
func redact(_ []string, a slog.Attr) slog.Attr {
	k := strings.ToLower(a.Key)
	for _, s := range sensitiveKeys {
		if strings.Contains(k, s) && k != "status_code" && k != "error_code" {
			return slog.String(a.Key, "[REDACTED]")
		}
	}
	return a
}

func WithContext(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, ctxKey{}, l)
}

func From(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(ctxKey{}).(*slog.Logger); ok {
		return l
	}
	return slog.Default()
}
