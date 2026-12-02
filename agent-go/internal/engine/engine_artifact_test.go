package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/config"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/fakemedia"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/protocol"
)

// uploadSink is a fake object store: it records the PUT the agent performs.
type uploadSink struct {
	server *httptest.Server

	mu          sync.Mutex
	method      string
	path        string
	contentType string
	body        []byte
	requests    int
}

func newUploadSink(t *testing.T, status int) *uploadSink {
	t.Helper()
	sink := &uploadSink{}
	sink.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sink.mu.Lock()
		sink.method = r.Method
		sink.path = r.URL.Path
		sink.contentType = r.Header.Get("Content-Type")
		sink.body = body
		sink.requests++
		sink.mu.Unlock()
		if status != 0 {
			http.Error(w, "store failure", status)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(sink.server.Close)
	return sink
}

func (s *uploadSink) snapshot() (method, path, contentType string, body []byte, requests int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.method, s.path, s.contentType, append([]byte(nil), s.body...), s.requests
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func artifactBackendConfig(ttsURL, imageURL string) *config.Config {
	return &config.Config{
		RequireModelInfo:     true,
		ProbeTimeoutMS:       2_000,
		InferenceTimeoutSecs: 10,
		TTSURL:               ttsURL,
		TTSHealthURL:         ttsURL + "/health",
		TTSModelID:           "kokoro",
		ImageURL:             imageURL,
		ImageHealthURL:       imageURL + "/health",
		ImageModelID:         "sdxl",
		Enabled:              []string{protocol.ModelTTS, protocol.ModelImage},
	}
}

func testTTSEngine(url string) *Engine {
	return &Engine{
		cfg: &config.Config{
			InferenceTimeoutSecs: 10,
			TTSURL:               url,
			TTSHealthURL:         url + "/health",
			TTSModelID:           "kokoro",
			Enabled:              []string{protocol.ModelTTS},
		},
		client:       &http.Client{Timeout: 5 * time.Second},
		capabilities: []string{protocol.ModelTTS},
	}
}

func testImageEngine(url string) *Engine {
	return &Engine{
		cfg: &config.Config{
			InferenceTimeoutSecs: 10,
			ImageURL:             url,
			ImageHealthURL:       url + "/health",
			ImageModelID:         "sdxl",
			Enabled:              []string{protocol.ModelImage},
		},
		client:       &http.Client{Timeout: 5 * time.Second},
		capabilities: []string{protocol.ModelImage},
	}
}

func ttsTask(t *testing.T, upload *protocol.Upload) Task {
	t.Helper()
	return Task{
		Capability: protocol.CapTTS,
		Model:      protocol.ModelTTS,
		Payload:    json.RawMessage(`{"text":"NEXUS GRID online","voice":"af_heart"}`),
		Upload:     upload,
	}
}

func TestTTSBackendUploadsArtifact(t *testing.T) {
	audio := []byte("RIFF\x10\x00\x00\x00WAVEfmt unique-audio-bytes")
	tts := fakemedia.TTS(fakemedia.Options{ModelID: "kokoro", Bytes: audio})
	defer tts.Close()
	sink := newUploadSink(t, 0)

	upload := &protocol.Upload{
		URL:      sink.server.URL + "/jobs/task-tts-1.wav",
		Headers:  map[string]string{"Content-Type": "audio/wav", "x-upload-token": "t0ken"},
		MaxBytes: 1 << 20,
	}
	e := testTTSEngine(tts.URL)
	result, err := e.executeInner(context.Background(), ttsTask(t, upload))
	if err != nil {
		t.Fatalf("executeInner: %v", err)
	}

	artifact, ok := result.(protocol.Artifact)
	if !ok {
		t.Fatalf("result is %T, want protocol.Artifact", result)
	}
	if artifact.Mime != "audio/wav" || artifact.Bytes != int64(len(audio)) ||
		artifact.SHA256 != sha256Hex(audio) {
		t.Fatalf("artifact = %+v", artifact)
	}

	method, path, contentType, body, requests := sink.snapshot()
	if requests != 1 || method != http.MethodPut || path != "/jobs/task-tts-1.wav" {
		t.Fatalf("upload = %s %s (%d requests)", method, path, requests)
	}
	if contentType != "audio/wav" {
		t.Fatalf("upload content type = %q", contentType)
	}
	if string(body) != string(audio) {
		t.Fatalf("uploaded %d bytes, want %d", len(body), len(audio))
	}
}

func TestImageBackendClampsGeometryAndUploads(t *testing.T) {
	var gotBody map[string]any
	image := fakemedia.Image(fakemedia.Options{
		ModelID: "sdxl",
		Body:    func(body map[string]any) { gotBody = body },
	})
	defer image.Close()
	sink := newUploadSink(t, 0)

	e := testImageEngine(image.URL)
	task := Task{
		Capability: protocol.CapImage,
		Model:      protocol.ModelImage,
		Payload:    json.RawMessage(`{"prompt":"a lighthouse at dusk","width":9999,"height":0,"steps":5000}`),
		Upload:     &protocol.Upload{URL: sink.server.URL + "/jobs/task-img-1.png"},
	}
	result, err := e.executeInner(context.Background(), task)
	if err != nil {
		t.Fatalf("executeInner: %v", err)
	}

	if gotBody["width"] != float64(maxImageDimension) {
		t.Fatalf("width forwarded = %v", gotBody["width"])
	}
	if gotBody["height"] != float64(defaultImageDimension) {
		t.Fatalf("height forwarded = %v", gotBody["height"])
	}
	if gotBody["steps"] != float64(maxImageSteps) {
		t.Fatalf("steps forwarded = %v", gotBody["steps"])
	}

	artifact, ok := result.(protocol.Artifact)
	if !ok || artifact.Mime != "image/png" {
		t.Fatalf("result = %#v", result)
	}
	if _, _, contentType, body, _ := sink.snapshot(); contentType != "image/png" ||
		string(body) != string(fakemedia.DefaultImage) {
		t.Fatalf("upload content type/body = %q/%d bytes", contentType, len(body))
	}
}

func TestArtifactBackendsRejectBadTasks(t *testing.T) {
	tts := fakemedia.TTS(fakemedia.Options{ModelID: "kokoro"})
	defer tts.Close()
	image := fakemedia.Image(fakemedia.Options{ModelID: "sdxl"})
	defer image.Close()
	sink := newUploadSink(t, 0)

	valid := &protocol.Upload{URL: sink.server.URL + "/jobs/x.bin"}
	cases := map[string]struct {
		engine *Engine
		task   Task
	}{
		"tts missing text": {
			testTTSEngine(tts.URL),
			Task{Capability: protocol.CapTTS, Model: protocol.ModelTTS,
				Payload: json.RawMessage(`{"voice":"af_heart"}`), Upload: valid},
		},
		"tts blank text": {
			testTTSEngine(tts.URL),
			Task{Capability: protocol.CapTTS, Model: protocol.ModelTTS,
				Payload: json.RawMessage(`{"text":"   "}`), Upload: valid},
		},
		"tts missing upload": {
			testTTSEngine(tts.URL),
			Task{Capability: protocol.CapTTS, Model: protocol.ModelTTS,
				Payload: json.RawMessage(`{"text":"hi"}`)},
		},
		"tts bad upload url": {
			testTTSEngine(tts.URL),
			Task{Capability: protocol.CapTTS, Model: protocol.ModelTTS,
				Payload: json.RawMessage(`{"text":"hi"}`),
				Upload:  &protocol.Upload{URL: "file:///tmp/x.wav"}},
		},
		"image missing prompt": {
			testImageEngine(image.URL),
			Task{Capability: protocol.CapImage, Model: protocol.ModelImage,
				Payload: json.RawMessage(`{"width":512}`), Upload: valid},
		},
		"image missing upload": {
			testImageEngine(image.URL),
			Task{Capability: protocol.CapImage, Model: protocol.ModelImage,
				Payload: json.RawMessage(`{"prompt":"a cat"}`)},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := tc.engine.executeInner(context.Background(), tc.task); err == nil {
				t.Fatal("expected the task to be rejected")
			}
		})
	}
	if _, _, _, _, requests := sink.snapshot(); requests != 0 {
		t.Fatalf("rejected tasks uploaded %d artifact(s)", requests)
	}
}

func TestArtifactBackendTimeout(t *testing.T) {
	tts := fakemedia.TTS(fakemedia.Options{
		ModelID: "kokoro",
		Delay:   time.Second,
	})
	defer tts.Close()
	sink := newUploadSink(t, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	e := testTTSEngine(tts.URL)
	_, err := e.executeInner(ctx, ttsTask(t, &protocol.Upload{URL: sink.server.URL + "/jobs/x.wav"}))
	if err == nil {
		t.Fatal("expected the slow backend to time out")
	}
	if _, _, _, _, requests := sink.snapshot(); requests != 0 {
		t.Fatalf("timed-out task uploaded %d artifact(s)", requests)
	}
}

func TestArtifactBackendRejectsOversizedProduct(t *testing.T) {
	oversized := make([]byte, 2048)
	tts := fakemedia.TTS(fakemedia.Options{ModelID: "kokoro", Bytes: oversized})
	defer tts.Close()
	sink := newUploadSink(t, 0)

	e := testTTSEngine(tts.URL)
	_, err := e.executeInner(context.Background(), ttsTask(t, &protocol.Upload{
		URL:      sink.server.URL + "/jobs/x.wav",
		MaxBytes: 1024,
	}))
	if err == nil || !strings.Contains(err.Error(), "exceeds the 1024 byte limit") {
		t.Fatalf("err = %v", err)
	}
	if _, _, _, _, requests := sink.snapshot(); requests != 0 {
		t.Fatalf("oversized product was uploaded")
	}
}

func TestArtifactUploadFailureFailsTask(t *testing.T) {
	tts := fakemedia.TTS(fakemedia.Options{ModelID: "kokoro"})
	defer tts.Close()
	sink := newUploadSink(t, http.StatusInternalServerError)

	e := testTTSEngine(tts.URL)
	_, err := e.executeInner(context.Background(), ttsTask(t, &protocol.Upload{
		URL: sink.server.URL + "/jobs/x.wav",
	}))
	if err == nil || !strings.Contains(err.Error(), "artifact upload returned HTTP 500") {
		t.Fatalf("err = %v", err)
	}
	if _, _, _, _, requests := sink.snapshot(); requests != 1 {
		t.Fatalf("upload requests = %d, want 1", requests)
	}
}

func TestNewVerifiesArtifactBackendIdentity(t *testing.T) {
	tts := fakemedia.TTS(fakemedia.Options{ModelID: "kokoro"})
	defer tts.Close()
	image := fakemedia.Image(fakemedia.Options{ModelID: "sdxl-turbo"})
	defer image.Close()

	cfg := artifactBackendConfig(tts.URL, image.URL)
	eng, err := New(context.Background(), cfg,
		protocol.ModelAdvert{
			Slug: protocol.ModelTTS, Version: "1.0.0",
			Capability: protocol.CapTTS, Backend: "kokoro",
		},
		protocol.ModelAdvert{
			Slug: protocol.ModelImage, Version: "1.0.0",
			Capability: protocol.CapImage, Backend: "sdxl",
		},
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	adverts := eng.ModelAdverts()
	if len(adverts) != 1 || adverts[0].Key() != "kokoro@1.0.0" {
		t.Fatalf("adverts = %+v; the mismatched image backend must be dropped", adverts)
	}

	// With nothing healthy New is a hard error, like the TEI path.
	if _, err := New(context.Background(), cfg, protocol.ModelAdvert{
		Slug: protocol.ModelImage, Version: "1.0.0",
		Capability: protocol.CapImage, Backend: "sdxl",
	}); err == nil {
		t.Fatal("New accepted an image backend serving a different model")
	}

	// The probed engine serves the task end to end, using the exact route.
	sink := newUploadSink(t, 0)
	result, latency, errMsg := eng.ExecuteTaskContext(context.Background(), protocol.ServerMessage{
		Type:       "task",
		TaskID:     "task-tts-1",
		Capability: protocol.CapTTS,
		Model:      protocol.ModelTTS,
		Version:    "1.0.0",
		Backend:    "kokoro",
		Payload:    json.RawMessage(`{"text":"hello","voice":"af_heart"}`),
		Upload:     &protocol.Upload{URL: sink.server.URL + "/jobs/task-tts-1.wav", MaxBytes: 1 << 20},
	})
	if errMsg != "" {
		t.Fatalf("ExecuteTaskContext: %s", errMsg)
	}
	if _, ok := result.(protocol.Artifact); !ok {
		t.Fatalf("result = %T, want protocol.Artifact", result)
	}
	if latency > 5_000 {
		t.Fatalf("latency = %dms", latency)
	}
	if _, _, _, body, _ := sink.snapshot(); string(body) != string(fakemedia.DefaultAudio) {
		t.Fatalf("uploaded body differs from the backend product")
	}
}

func TestModelEndpointsOverridesArtifactBackend(t *testing.T) {
	tts := fakemedia.TTS(fakemedia.Options{ModelID: "kokoro"})
	defer tts.Close()

	cfg := artifactBackendConfig("http://127.0.0.1:1", "http://127.0.0.1:1")
	cfg.ModelEndpoints = map[string]string{protocol.ModelTTS: tts.URL}
	eng, err := New(context.Background(), cfg, protocol.ModelAdvert{
		Slug: protocol.ModelTTS, Version: "1.0.0",
		Capability: protocol.CapTTS, Backend: "kokoro",
	})
	if err != nil {
		t.Fatalf("New with MODEL_ENDPOINTS override: %v", err)
	}
	if adverts := eng.ModelAdverts(); len(adverts) != 1 || adverts[0].Key() != "kokoro@1.0.0" {
		t.Fatalf("adverts = %+v", adverts)
	}
}
