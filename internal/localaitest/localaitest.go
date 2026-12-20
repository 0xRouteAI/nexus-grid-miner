// Package localaitest is an in-process stand-in for a local OpenAI-compatible
// inference server (LocalAI), used by tests that need a healthy chat backend
// without a GPU.
package localaitest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"
)

// Options tune the fake server.
type Options struct {
	// ModelID is what GET /v1/models reports.
	ModelID string
	// Delay is added to every chat completion call.
	Delay time.Duration
}

// New starts a fake LocalAI-compatible server. Close it with t.Cleanup or defer.
func New(opts Options) *httptest.Server {
	modelID := opts.ModelID
	if modelID == "" {
		modelID = "qwen3-8b"
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health", "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": "list",
				"data":   []map[string]any{{"id": modelID, "object": "model"}},
			})
		case "/v1/chat/completions":
			var body struct {
				Stream bool `json:"stream"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			time.Sleep(opts.Delay)
			if body.Stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{"role": "assistant", "content": "hello"},
				}},
				"usage": map[string]any{"prompt_tokens": 3, "completion_tokens": 1, "total_tokens": 4},
			})
		default:
			http.NotFound(w, r)
		}
	}))
}
