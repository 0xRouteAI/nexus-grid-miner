// Package fakemedia is an in-process stand-in for the two artifact backends:
// Kokoro-FastAPI (`POST /v1/audio/speech`) and ComfyUI (`/prompt`,
// `/history`, `/view`). Tests use it to exercise artifact tasks without a GPU.
package fakemedia

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

// Options tune the fake backend.
type Options struct {
	// ModelID is what the identity route reports: the OpenAI model id for TTS
	// (`/v1/models`) or the checkpoint name for ComfyUI
	// (`/object_info/CheckpointLoaderSimple`).
	ModelID string
	// Delay is how long a generation takes before the result is available.
	Delay time.Duration
	// Bytes is the product the generating call returns. Empty means a small
	// per-backend default.
	Bytes []byte
	// Status, when non-zero, makes the generating call fail with that status.
	Status int
	// Body, when set, receives the decoded JSON request body.
	Body func(map[string]any)
	// HistoryStatus, when set to "error", makes ComfyUI report a failed prompt.
	HistoryStatus string
	// OnPrompt is called after a prompt is accepted (ComfyUI only).
	OnPrompt func()
	// OnHistory is called on every /history poll (ComfyUI only).
	OnHistory func()
	// OnInterrupt is called when the agent cancels via /interrupt.
	OnInterrupt func()
}

// DefaultAudio is the fake TTS product (a RIFF/WAVE header plus payload).
var DefaultAudio = []byte("RIFF\x24\x00\x00\x00WAVEfmt fake-audio")

// DefaultImage is the fake image product (a PNG signature plus payload).
var DefaultImage = []byte("\x89PNG\r\n\x1a\nfake-image")

// TTS starts a fake Kokoro-FastAPI server. Close it with t.Cleanup or defer.
func TTS(opts Options) *httptest.Server {
	if len(opts.Bytes) == 0 {
		opts.Bytes = DefaultAudio
	}
	modelID := opts.ModelID
	if modelID == "" {
		modelID = "kokoro"
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			writeJSON(w, map[string]string{"status": "healthy"})
		case "/v1/models":
			writeJSON(w, map[string]any{
				"object": "list",
				"data": []map[string]string{
					{"id": modelID, "object": "model", "owned_by": "kokoro"},
				},
			})
		case "/v1/audio/speech":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if opts.Body != nil {
				opts.Body(body)
			}
			if !wait(r, opts.Delay) {
				return
			}
			if opts.Status != 0 {
				http.Error(w, "tts backend failure", opts.Status)
				return
			}
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(opts.Bytes)
		default:
			http.NotFound(w, r)
		}
	}))
}

// comfyState is the minimal prompt lifecycle a fake ComfyUI needs.
type comfyState struct {
	mu       sync.Mutex
	promptID string
	readyAt  time.Time
}

// ComfyUI starts a fake ComfyUI server. Close it with t.Cleanup or defer.
func ComfyUI(opts Options) *httptest.Server {
	if len(opts.Bytes) == 0 {
		opts.Bytes = DefaultImage
	}
	checkpoint := opts.ModelID
	if checkpoint == "" {
		checkpoint = "sd_xl_base_1.0.safetensors"
	}
	state := &comfyState{}

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/system_stats":
			writeJSON(w, map[string]any{
				"system":  map[string]any{"os": "posix", "comfyui_version": "fake"},
				"devices": []any{map[string]any{"name": "fake-gpu", "type": "cuda"}},
			})

		case r.URL.Path == "/object_info/CheckpointLoaderSimple":
			writeJSON(w, map[string]any{
				"CheckpointLoaderSimple": map[string]any{
					"input": map[string]any{
						"required": map[string]any{
							"ckpt_name": []any{
								[]string{checkpoint},
								map[string]any{"tooltip": "fake checkpoint"},
							},
						},
					},
					"output": []string{"MODEL", "CLIP", "VAE"},
				},
			})

		case r.URL.Path == "/prompt":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if opts.Body != nil {
				opts.Body(body)
			}
			if opts.Status != 0 {
				http.Error(w, "comfy backend failure", opts.Status)
				return
			}
			state.mu.Lock()
			state.promptID = "prompt-1"
			state.readyAt = time.Now().Add(opts.Delay)
			promptID := state.promptID
			state.mu.Unlock()
			if opts.OnPrompt != nil {
				opts.OnPrompt()
			}
			writeJSON(w, map[string]any{
				"prompt_id":   promptID,
				"number":      1,
				"node_errors": map[string]any{},
			})

		case strings.HasPrefix(r.URL.Path, "/history/"):
			if opts.OnHistory != nil {
				opts.OnHistory()
			}
			promptID := strings.TrimPrefix(r.URL.Path, "/history/")
			if !historyReady(state, promptID) {
				writeJSON(w, map[string]any{})
				return
			}
			if opts.HistoryStatus == "error" {
				writeJSON(w, map[string]any{
					promptID: map[string]any{
						"status": map[string]any{
							"status_str": "error",
							"completed":  false,
							"messages": []any{
								[]any{"execution_error", map[string]any{
									"node_id":           "5",
									"exception_message": "CUDA out of memory",
								}},
							},
						},
						"outputs": map[string]any{},
					},
				})
				return
			}
			writeJSON(w, map[string]any{
				promptID: map[string]any{
					"status": map[string]any{
						"status_str": "success",
						"completed":  true,
						"messages":   []any{},
					},
					"outputs": map[string]any{
						"7": map[string]any{
							"images": []map[string]string{{
								"filename":  "nexus_00001_.png",
								"subfolder": "",
								"type":      "output",
							}},
						},
					},
				},
			})

		case r.URL.Path == "/queue":
			state.mu.Lock()
			promptID := state.promptID
			pending := promptID != "" && time.Now().Before(state.readyAt)
			state.mu.Unlock()
			if pending {
				writeJSON(w, map[string]any{
					"queue_running": [][]any{{1, promptID, map[string]any{}, map[string]any{}, []any{}}},
					"queue_pending": [][]any{},
				})
				return
			}
			writeJSON(w, map[string]any{
				"queue_running": [][]any{},
				"queue_pending": [][]any{},
			})

		case r.URL.Path == "/view":
			if opts.Status != 0 {
				http.Error(w, "comfy view failure", opts.Status)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(opts.Bytes)

		case r.URL.Path == "/interrupt":
			state.mu.Lock()
			state.promptID = ""
			state.mu.Unlock()
			if opts.OnInterrupt != nil {
				opts.OnInterrupt()
			}
			writeJSON(w, map[string]any{})

		default:
			http.NotFound(w, r)
		}
	}))
}

// historyReady reports whether promptID has finished generating.
func historyReady(state *comfyState, promptID string) bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	return promptID != "" && promptID == state.promptID && !time.Now().Before(state.readyAt)
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

// wait applies the configured delay, aborting when the client goes away so a
// timeout test does not leave the handler sleeping.
func wait(r *http.Request, delay time.Duration) bool {
	if delay <= 0 {
		return true
	}
	select {
	case <-time.After(delay):
		return true
	case <-r.Context().Done():
		return false
	}
}
