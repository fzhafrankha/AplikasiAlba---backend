package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
)

// OpenAI talks to any OpenAI-compatible /chat/completions endpoint (OpenAI, OpenRouter, Groq,
// vLLM, Ollama, ...). Only the widely supported subset of the API is used.
type OpenAI struct {
	baseURL     string
	apiKey      string
	model       string
	visionModel string
	maxTokens   int
	http        *http.Client
	retryDelay  time.Duration
}

func NewOpenAI(baseURL, apiKey, model, visionModel string, maxTokens int, timeout time.Duration) *OpenAI {
	if visionModel == "" {
		visionModel = model
	}
	return &OpenAI{baseURL: strings.TrimRight(baseURL, "/"), apiKey: apiKey, model: model, visionModel: visionModel,
		maxTokens: maxTokens, http: &http.Client{Timeout: timeout}, retryDelay: time.Second}
}

type chatMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"` // string, or []contentPart for images
}

type contentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

type chatRequest struct {
	Model          string        `json:"model"`
	Messages       []chatMessage `json:"messages"`
	MaxTokens      int           `json:"max_tokens,omitempty"`
	ResponseFormat any           `json:"response_format,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
			Refusal string `json:"refusal"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
}

// apiError is a non-2xx answer from the provider.
type apiError struct {
	Status int
	Body   string
}

func (e *apiError) Error() string { return fmt.Sprintf("ai provider status %d: %s", e.Status, e.Body) }

func unavailable(err error) error {
	return &apperr.Error{Status: ErrAIUnavailable.Status, Code: ErrAIUnavailable.Code, Message: ErrAIUnavailable.Message, Err: err}
}

func (o *OpenAI) post(ctx context.Context, req chatRequest) (*chatResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, unavailable(ctx.Err())
			case <-time.After(o.retryDelay * time.Duration(attempt)):
			}
		}
		hr, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		hr.Header.Set("Content-Type", "application/json")
		if o.apiKey != "" {
			hr.Header.Set("Authorization", "Bearer "+o.apiKey)
		}
		resp, err := o.http.Do(hr)
		if err != nil {
			lastErr = err
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = &apiError{Status: resp.StatusCode, Body: truncateStr(string(data), 300)}
			continue
		}
		if resp.StatusCode >= 300 {
			return nil, &apiError{Status: resp.StatusCode, Body: truncateStr(string(data), 500)}
		}
		var out chatResponse
		if err := json.Unmarshal(data, &out); err != nil {
			return nil, fmt.Errorf("decode ai response: %w", err)
		}
		return &out, nil
	}
	return nil, unavailable(lastErr)
}

func truncateStr(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func (o *OpenAI) complete(ctx context.Context, req chatRequest) (string, Usage, error) {
	if req.MaxTokens == 0 {
		req.MaxTokens = o.maxTokens
	}
	resp, err := o.post(ctx, req)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) {
			return "", Usage{}, apperr.Internal(err)
		}
		return "", Usage{}, err
	}
	u := Usage{InputTokens: resp.Usage.PromptTokens, OutputTokens: resp.Usage.CompletionTokens}
	if len(resp.Choices) == 0 {
		return "", u, unavailable(errors.New("ai provider returned no choices"))
	}
	ch := resp.Choices[0]
	switch {
	case ch.Message.Refusal != "" || ch.FinishReason == "content_filter":
		return "", u, ErrAIRefused
	case ch.FinishReason == "length":
		return "", u, ErrAITruncated
	}
	return ch.Message.Content, u, nil
}

func (o *OpenAI) Chat(ctx context.Context, system string, turns []Turn) (string, Usage, error) {
	msgs := []chatMessage{{Role: "system", Content: system}}
	for _, t := range turns {
		msgs = append(msgs, chatMessage{Role: t.Role, Content: t.Content})
	}
	return o.complete(ctx, chatRequest{Model: o.model, Messages: msgs})
}

// structured asks for schema-constrained JSON. Providers that reject json_schema get one retry in
// json_object mode with the schema embedded in the prompt; the output is decoded either way.
func (o *OpenAI) structured(ctx context.Context, model, system string, user []contentPart, schema map[string]any, out any) (Usage, error) {
	msgs := []chatMessage{{Role: "system", Content: system}, {Role: "user", Content: user}}
	req := chatRequest{Model: model, Messages: msgs, ResponseFormat: map[string]any{
		"type":        "json_schema",
		"json_schema": map[string]any{"name": "result", "strict": true, "schema": schema},
	}}
	text, u, err := o.complete(ctx, req)
	if isFormatRejection(err) {
		schemaJSON, _ := json.Marshal(schema)
		hint := contentPart{Type: "text", Text: "Respond with a single JSON object only, matching this JSON Schema exactly:\n" + string(schemaJSON)}
		req.Messages = []chatMessage{{Role: "system", Content: system}, {Role: "user", Content: append(user, hint)}}
		req.ResponseFormat = map[string]any{"type": "json_object"}
		text, u, err = o.complete(ctx, req)
	}
	if err != nil {
		return u, err
	}
	if err := json.Unmarshal([]byte(stripFences(text)), out); err != nil {
		return u, apperr.Internal(fmt.Errorf("decode AI JSON: %w", err))
	}
	return u, nil
}

// isFormatRejection detects a 400 caused by an unsupported response_format.
func isFormatRejection(err error) bool {
	var ae *apiError
	if !errors.As(err, &ae) || ae.Status != http.StatusBadRequest {
		return false
	}
	b := strings.ToLower(ae.Body)
	return strings.Contains(b, "response_format") || strings.Contains(b, "json_schema")
}

// stripFences tolerates models that wrap JSON in ```json fences despite the format request.
func stripFences(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		s = strings.TrimPrefix(s, "```json")
		s = strings.TrimPrefix(s, "```")
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	}
	return strings.TrimSpace(s)
}

func (o *OpenAI) JSON(ctx context.Context, system, prompt string, schema map[string]any, out any) (Usage, error) {
	return o.structured(ctx, o.model, system, []contentPart{{Type: "text", Text: prompt}}, schema, out)
}

// JSONWithFile sends the image inline as a data URI so the private storage URL never leaves the backend.
func (o *OpenAI) JSONWithFile(ctx context.Context, system, prompt string, file []byte, contentType string, schema map[string]any, out any) (Usage, error) {
	if !strings.HasPrefix(contentType, "image/") {
		return Usage{}, ErrUnsupportedFile
	}
	uri := "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(file)
	parts := []contentPart{{Type: "image_url", ImageURL: &imageURL{URL: uri}}, {Type: "text", Text: prompt}}
	return o.structured(ctx, o.visionModel, system, parts, schema, out)
}

var ErrUnsupportedFile = apperr.Unprocessable("OCR_UNSUPPORTED_FILE", "Analisis otomatis hanya untuk gambar (JPG, PNG, WebP).")
