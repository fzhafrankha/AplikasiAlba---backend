package ai

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
)

// Turn is one message of a conversation passed to the provider.
type Turn struct {
	Role    string // "user" | "assistant"
	Content string
}

type Usage struct {
	InputTokens  int64
	OutputTokens int64
}

// Provider is the AI boundary used by the service; tests replace it with a fake.
type Provider interface {
	// Chat returns a free-text reply.
	Chat(ctx context.Context, system string, turns []Turn) (string, Usage, error)
	// JSON returns a response constrained to schema, decoded into out.
	JSON(ctx context.Context, system, prompt string, schema map[string]any, out any) (Usage, error)
	// JSONWithFile is JSON with an attached image.
	JSONWithFile(ctx context.Context, system, prompt string, file []byte, contentType string, schema map[string]any, out any) (Usage, error)
}

var (
	ErrAIUnavailable = apperr.New(http.StatusServiceUnavailable, "AI_UNAVAILABLE", "Asisten AI sedang sibuk, coba lagi sebentar.")
	ErrAIRefused     = apperr.Unprocessable("AI_REFUSED", "Permintaan ini tidak dapat diproses oleh asisten AI.")
	ErrAITruncated   = apperr.New(http.StatusBadGateway, "AI_INCOMPLETE", "Respons AI terpotong, coba persempit permintaan.")
)

// Download fetches a presigned object for analysis, bounded to 10 MB.
func Download(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 10<<20+1))
}

// Unconfigured is used when no AI endpoint is set: AI endpoints answer 503 instead of crashing.
type Unconfigured struct{}

var errNoAI = apperr.New(http.StatusServiceUnavailable, "AI_NOT_CONFIGURED", "Asisten AI belum dikonfigurasi.")

func (Unconfigured) Chat(context.Context, string, []Turn) (string, Usage, error) {
	return "", Usage{}, errNoAI
}
func (Unconfigured) JSON(context.Context, string, string, map[string]any, any) (Usage, error) {
	return Usage{}, errNoAI
}
func (Unconfigured) JSONWithFile(context.Context, string, string, []byte, string, map[string]any, any) (Usage, error) {
	return Usage{}, errNoAI
}
