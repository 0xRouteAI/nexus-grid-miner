// Package fakemedia is an in-process stand-in for the artifact backends: a
// TTS service (POST /tts -> audio bytes) and an image service (POST /image ->
// image bytes). Tests use it to exercise artifact tasks without a GPU.
package fakemedia

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"
)

// Options tune the fake backend.
type Options struct {
	// ModelID is what GET /info reports.
	ModelID string
	// Delay is added to the generating call.
	Delay time.Duration
	// Bytes is the body the generating call returns. Empty means a small
	// per-backend default.
	Bytes []byte
	// Status, when non-zero, makes the generating call fail with that status.
	Status int
	// Body, when set, receives the decoded JSON request body.
	Body func(map[string]any)
}

// DefaultAudio is the fake TTS product (a RIFF/WAVE header plus payload).
var DefaultAudio = []byte("RIFF\x24\x00\x00\x00WAVEfmt fake-audio")

// DefaultImage is the fake image product (a PNG signature plus payload).
var DefaultImage = []byte("\x89PNG\r\n\x1a\nfake-image")

// TTS starts a fake speech backend. Close it with t.Cleanup or defer.
func TTS(opts Options) *httptest.Server {
	if len(opts.Bytes) == 0 {
		opts.Bytes = DefaultAudio
	}
	return newServer(opts, "/tts")
}

// Image starts a fake image backend. Close it with t.Cleanup or defer.
func Image(opts Options) *httptest.Server {
	if len(opts.Bytes) == 0 {
		opts.Bytes = DefaultImage
	}
	return newServer(opts, "/image")
}

func newServer(opts Options, generatePath string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		case "/info":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"model_id": opts.ModelID})
		case generatePath:
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if opts.Body != nil {
				opts.Body(body)
			}
			if opts.Delay > 0 {
				select {
				case <-time.After(opts.Delay):
				case <-r.Context().Done():
					return
				}
			}
			if opts.Status != 0 {
				http.Error(w, "backend failure", opts.Status)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(opts.Bytes)
		default:
			http.NotFound(w, r)
		}
	}))
}
