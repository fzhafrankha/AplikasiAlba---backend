package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
)

func reply(w http.ResponseWriter, content, finish string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"content": content}, "finish_reason": finish}},
		"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
	})
}

var schema = map[string]any{"type": "object", "properties": map[string]any{"ok": map[string]any{"type": "boolean"}},
	"required": []string{"ok"}, "additionalProperties": false}

func TestJSONSchemaRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("bad request %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		rf := req["response_format"].(map[string]any)
		if rf["type"] != "json_schema" || req["model"] != "m" {
			t.Errorf("unexpected request %v", req)
		}
		reply(w, `{"ok":true}`, "stop")
	}))
	defer srv.Close()
	o := NewOpenAI(srv.URL+"/v1", "k", "m", "", 100, 5*time.Second)
	var out struct{ OK bool }
	u, err := o.JSON(context.Background(), "sys", "hi", schema, &out)
	if err != nil || !out.OK || u.InputTokens != 10 {
		t.Fatal(out, u, err)
	}
}

func TestFallsBackToJSONObject(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if atomic.AddInt32(&calls, 1) == 1 {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"message":"response_format json_schema is not supported"}}`))
			return
		}
		if req["response_format"].(map[string]any)["type"] != "json_object" {
			t.Errorf("second call should use json_object: %v", req["response_format"])
		}
		reply(w, "```json\n{\"ok\":true}\n```", "stop")
	}))
	defer srv.Close()
	o := NewOpenAI(srv.URL, "", "m", "", 100, 5*time.Second)
	var out struct{ OK bool }
	if _, err := o.JSON(context.Background(), "sys", "hi", schema, &out); err != nil || !out.OK || calls != 2 {
		t.Fatal(out, calls, err)
	}
}

func TestFinishReasonsAndRetries(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch atomic.AddInt32(&calls, 1) {
		case 1:
			w.WriteHeader(503) // retried
		case 2:
			reply(w, "partial", "length")
		default:
			reply(w, "", "content_filter")
		}
	}))
	defer srv.Close()
	o := NewOpenAI(srv.URL, "", "m", "", 100, 5*time.Second)
	o.retryDelay = time.Millisecond
	if _, _, err := o.Chat(context.Background(), "s", []Turn{{Role: "user", Content: "x"}}); !errors.Is(err, ErrAITruncated) {
		t.Fatalf("want truncated, got %v", err)
	}
	if _, _, err := o.Chat(context.Background(), "s", nil); !errors.Is(err, ErrAIRefused) {
		t.Fatalf("want refused, got %v", err)
	}
}

func TestImageSentAsDataURIAndPDFRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["model"] != "vision" {
			t.Errorf("vision model not used: %v", req["model"])
		}
		raw, _ := json.Marshal(req["messages"])
		if !strings.Contains(string(raw), "data:image/png;base64,") {
			t.Errorf("image not inlined: %s", raw)
		}
		reply(w, `{"ok":true}`, "stop")
	}))
	defer srv.Close()
	o := NewOpenAI(srv.URL, "", "m", "vision", 100, 5*time.Second)
	var out struct{ OK bool }
	if _, err := o.JSONWithFile(context.Background(), "s", "p", []byte{1, 2}, "image/png", schema, &out); err != nil || !out.OK {
		t.Fatal(err)
	}
	_, err := o.JSONWithFile(context.Background(), "s", "p", []byte{1}, "application/pdf", schema, &out)
	if e, ok := apperr.As(err); !ok || e.Code != "OCR_UNSUPPORTED_FILE" {
		t.Fatal(err)
	}
}
