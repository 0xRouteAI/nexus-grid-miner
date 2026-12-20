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
		ImageURL:             imageURL,
		ImageHealthURL:       imageURL + "/system_stats",
		ImageModelID:         "sd_xl_base_1.0.safetensors",
		Enabled:              []string{protocol.ModelTTS, protocol.ModelImage},
	}
}

// testTTSEngineWithModel registers one TTS route whose catalog model_ref is
// the backend model id the engine must inject.
func testTTSEngineWithModel(url, modelRef string) *Engine {
	advert := protocol.ModelAdvert{
		Slug: protocol.ModelTTS, Version: "1.0.0",
		Capability: protocol.CapTTS, Backend: "kokoro", ModelRef: modelRef,
	}
	return &Engine{
		cfg: &config.Config{
			InferenceTimeoutSecs: 10,
			TTSURL:               url,
			TTSHealthURL:         url + "/health",
			Enabled:              []string{protocol.ModelTTS},
		},
		client:       &http.Client{Timeout: 5 * time.Second},
		capabilities: []string{protocol.ModelTTS},
		routes: map[string]route{
			advert.Key(): {Advert: advert, Endpoint: url, Health: url + "/health"},
		},
	}
}

func testTTSEngine(url string) *Engine { return testTTSEngineWithModel(url, "kokoro") }

func testImageEngine(url string) *Engine {
	return &Engine{
		cfg: &config.Config{
			InferenceTimeoutSecs: 10,
			ImageURL:             url,
			ImageHealthURL:       url + "/system_stats",
			ImageModelID:         "sd_xl_base_1.0.safetensors",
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

func imageTask(t *testing.T, payload string, upload *protocol.Upload) Task {
	t.Helper()
	return Task{
		Capability: protocol.CapImage,
		Model:      protocol.ModelImage,
		Payload:    json.RawMessage(payload),
		Upload:     upload,
	}
}

// input returns one node's inputs from a decoded ComfyUI API graph.
func input(t *testing.T, graph map[string]any, node string) map[string]any {
	t.Helper()
	entry, ok := graph[node].(map[string]any)
	if !ok {
		t.Fatalf("graph node %s is %T", node, graph[node])
	}
	inputs, ok := entry["inputs"].(map[string]any)
	if !ok {
		t.Fatalf("graph node %s has no inputs", node)
	}
	return inputs
}

func TestTTSBackendUploadsArtifact(t *testing.T) {
	audio := []byte("RIFF\x10\x00\x00\x00WAVEfmt unique-audio-bytes")
	var gotBody map[string]any
	tts := fakemedia.TTS(fakemedia.Options{
		ModelID: "kokoro",
		Bytes:   audio,
		Body:    func(body map[string]any) { gotBody = body },
	})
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

	// The server payload is neutral; the engine owns the Kokoro request shape.
	if gotBody["model"] != "kokoro" || gotBody["input"] != "NEXUS GRID online" ||
		gotBody["voice"] != "af_heart" || gotBody["response_format"] != "wav" ||
		gotBody["speed"] != 1.0 {
		t.Fatalf("tts request body = %+v", gotBody)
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

// TestTTSModelFollowsCatalogModelRef proves the OpenAI "model" field is the
// route's model_ref, so one agent can serve several TTS models (kokoro,
// Qwen3-TTS, ...) with their own MODEL_ENDPOINTS and catalog entries.
func TestTTSModelFollowsCatalogModelRef(t *testing.T) {
	var gotBody map[string]any
	tts := fakemedia.TTS(fakemedia.Options{
		ModelID: "qwen3-tts",
		Body:    func(body map[string]any) { gotBody = body },
	})
	defer tts.Close()
	sink := newUploadSink(t, 0)

	e := testTTSEngineWithModel(tts.URL, "qwen3-tts")
	if _, err := e.executeInner(context.Background(), ttsTask(t,
		&protocol.Upload{URL: sink.server.URL + "/jobs/x.wav"})); err != nil {
		t.Fatalf("executeInner: %v", err)
	}
	if gotBody["model"] != "qwen3-tts" {
		t.Fatalf("model = %v, want the catalog model_ref", gotBody["model"])
	}
}

func TestImageBackendSendsWorkflowAndUploads(t *testing.T) {
	var gotBody map[string]any
	image := fakemedia.ComfyUI(fakemedia.Options{
		ModelID: "sd_xl_base_1.0.safetensors",
		Body:    func(body map[string]any) { gotBody = body },
	})
	defer image.Close()
	sink := newUploadSink(t, 0)

	e := testImageEngine(image.URL)
	task := imageTask(t,
		`{"prompt":"a lighthouse at dusk","width":9999,"height":0,"steps":5000}`,
		&protocol.Upload{URL: sink.server.URL + "/jobs/task-img-1.png"})
	result, err := e.executeInner(context.Background(), task)
	if err != nil {
		t.Fatalf("executeInner: %v", err)
	}

	if gotBody["client_id"] != "nexus-grid-miner" {
		t.Fatalf("client_id = %v", gotBody["client_id"])
	}
	graph, ok := gotBody["prompt"].(map[string]any)
	if !ok {
		t.Fatalf("prompt graph is %T", gotBody["prompt"])
	}
	if got := input(t, graph, "1")["ckpt_name"]; got != "sd_xl_base_1.0.safetensors" {
		t.Fatalf("ckpt_name = %v", got)
	}
	if got := input(t, graph, "2")["text"]; got != "a lighthouse at dusk" {
		t.Fatalf("positive prompt = %v", got)
	}
	if got := input(t, graph, "3")["text"]; got != "" {
		t.Fatalf("negative prompt = %v", got)
	}
	if got := input(t, graph, "4")["width"]; got != float64(maxImageDimension) {
		t.Fatalf("width = %v", got)
	}
	if got := input(t, graph, "4")["height"]; got != float64(defaultImageDimension) {
		t.Fatalf("height = %v", got)
	}
	if got := input(t, graph, "4")["batch_size"]; got != float64(1) {
		t.Fatalf("batch_size = %v", got)
	}
	sampler := input(t, graph, "5")
	if sampler["steps"] != float64(maxImageSteps) || sampler["cfg"] != 7.0 ||
		sampler["sampler_name"] != "euler" || sampler["scheduler"] != "normal" ||
		sampler["denoise"] != 1.0 {
		t.Fatalf("KSampler inputs = %+v", sampler)
	}
	if seed, ok := sampler["seed"].(float64); !ok || seed <= 0 {
		t.Fatalf("seed = %v", sampler["seed"])
	}
	if got := input(t, graph, "7")["filename_prefix"]; got != "nexus" {
		t.Fatalf("filename_prefix = %v", got)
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

func TestImageBackendReportsHistoryError(t *testing.T) {
	image := fakemedia.ComfyUI(fakemedia.Options{
		ModelID:       "sd_xl_base_1.0.safetensors",
		HistoryStatus: "error",
	})
	defer image.Close()
	sink := newUploadSink(t, 0)

	e := testImageEngine(image.URL)
	_, err := e.executeInner(context.Background(), imageTask(t,
		`{"prompt":"a cat"}`, &protocol.Upload{URL: sink.server.URL + "/jobs/x.png"}))
	if err == nil || !strings.Contains(err.Error(), "ComfyUI prompt failed") {
		t.Fatalf("err = %v", err)
	}
	if _, _, _, _, requests := sink.snapshot(); requests != 0 {
		t.Fatalf("failed prompt uploaded an artifact")
	}
}

func TestArtifactBackendsRejectBadTasks(t *testing.T) {
	tts := fakemedia.TTS(fakemedia.Options{ModelID: "kokoro"})
	defer tts.Close()
	image := fakemedia.ComfyUI(fakemedia.Options{ModelID: "sd_xl_base_1.0.safetensors"})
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
	// The prompt never finishes; the task context runs out first.
	tts := fakemedia.TTS(fakemedia.Options{ModelID: "kokoro"})
	defer tts.Close()
	image := fakemedia.ComfyUI(fakemedia.Options{
		ModelID: "sd_xl_base_1.0.safetensors",
		Delay:   10 * time.Second,
	})
	defer image.Close()
	sink := newUploadSink(t, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	e := testImageEngine(image.URL)
	started := time.Now()
	_, err := e.executeInner(ctx, imageTask(t,
		`{"prompt":"a cat"}`, &protocol.Upload{URL: sink.server.URL + "/jobs/x.png"}))
	if err == nil {
		t.Fatal("expected the slow backend to time out")
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
	if _, _, _, _, requests := sink.snapshot(); requests != 0 {
		t.Fatalf("timed-out task uploaded %d artifact(s)", requests)
	}
}

func TestComfyInterruptOnCancel(t *testing.T) {
	polling := make(chan struct{}, 1)
	interrupted := make(chan struct{}, 1)
	image := fakemedia.ComfyUI(fakemedia.Options{
		ModelID: "sd_xl_base_1.0.safetensors",
		Delay:   10 * time.Second,
		// The first history poll means /prompt already succeeded; cancelling
		// earlier would cancel the submission instead of the wait.
		OnHistory: func() {
			select {
			case polling <- struct{}{}:
			default:
			}
		},
		OnInterrupt: func() { interrupted <- struct{}{} },
	})
	defer image.Close()
	sink := newUploadSink(t, 0)

	ctx, cancel := context.WithCancel(context.Background())
	e := testImageEngine(image.URL)

	errs := make(chan error, 1)
	go func() {
		_, err := e.executeInner(ctx, imageTask(t,
			`{"prompt":"a cat"}`, &protocol.Upload{URL: sink.server.URL + "/jobs/x.png"}))
		errs <- err
	}()

	select {
	case <-polling:
	case <-time.After(5 * time.Second):
		t.Fatal("ComfyUI never received the prompt")
	}
	cancel()

	select {
	case err := <-errs:
		if err == nil {
			t.Fatal("cancelled task reported success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled task did not return")
	}

	select {
	case <-interrupted:
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not interrupt the cancelled ComfyUI prompt")
	}
}

func TestArtifactBackendRejectsOversizedProduct(t *testing.T) {
	oversized := make([]byte, 2048)
	image := fakemedia.ComfyUI(fakemedia.Options{
		ModelID: "sd_xl_base_1.0.safetensors",
		Bytes:   oversized,
	})
	defer image.Close()
	sink := newUploadSink(t, 0)

	e := testImageEngine(image.URL)
	_, err := e.executeInner(context.Background(), imageTask(t,
		`{"prompt":"a cat"}`,
		&protocol.Upload{URL: sink.server.URL + "/jobs/x.png", MaxBytes: 1024}))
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
	image := fakemedia.ComfyUI(fakemedia.Options{ModelID: "sdxl-turbo.safetensors"})
	defer image.Close()

	cfg := artifactBackendConfig(tts.URL, image.URL)
	bothEng, err := New(context.Background(), cfg,
		protocol.ModelAdvert{
			Slug: protocol.ModelTTS, Version: "1.0.0",
			Capability: protocol.CapTTS, Backend: "kokoro",
		},
		protocol.ModelAdvert{
			Slug: protocol.ModelImage, Version: "1.0.0",
			Capability: protocol.CapImage, Backend: "comfyui",
			ModelRef: "sd_xl_base_1.0.safetensors",
		},
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	adverts := bothEng.ModelAdverts()
	if len(adverts) != 1 || adverts[0].Key() != "kokoro@1.0.0" {
		t.Fatalf("adverts = %+v; the miner without the catalog checkpoint must be dropped", adverts)
	}

	// With nothing healthy New is a hard error, like the TEI path.
	if _, err := New(context.Background(), cfg, protocol.ModelAdvert{
		Slug: protocol.ModelImage, Version: "1.0.0",
		Capability: protocol.CapImage, Backend: "comfyui",
		ModelRef: "sd_xl_base_1.0.safetensors",
	}); err == nil {
		t.Fatal("New accepted a miner without the catalog checkpoint")
	}

	// A miner that does list the checkpoint is advertised.
	ready := fakemedia.ComfyUI(fakemedia.Options{ModelID: "sd_xl_base_1.0.safetensors"})
	defer ready.Close()
	imageEng, err := New(context.Background(), artifactBackendConfig(tts.URL, ready.URL),
		protocol.ModelAdvert{
			Slug: protocol.ModelImage, Version: "1.0.0",
			Capability: protocol.CapImage, Backend: "comfyui",
			ModelRef: "sd_xl_base_1.0.safetensors",
		},
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if adverts := imageEng.ModelAdverts(); len(adverts) != 1 || adverts[0].Key() != "sdxl@1.0.0" {
		t.Fatalf("adverts = %+v", adverts)
	}

	// The probed engine serves the TTS task end to end, using the exact route.

	sink := newUploadSink(t, 0)
	result, latency, errMsg := bothEng.ExecuteTaskContext(context.Background(), protocol.ServerMessage{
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

func TestTTSIdentityCheckIsOptIn(t *testing.T) {
	// Kokoro-FastAPI has no /info; the family check only runs when the
	// operator turns it on.
	tts := fakemedia.TTS(fakemedia.Options{ModelID: "kokoro-v2"})
	defer tts.Close()
	image := fakemedia.ComfyUI(fakemedia.Options{ModelID: "sd_xl_base_1.0.safetensors"})
	defer image.Close()

	advert := protocol.ModelAdvert{
		Slug: protocol.ModelTTS, Version: "1.0.0",
		Capability: protocol.CapTTS, Backend: "kokoro", ModelRef: "kokoro",
	}

	cfg := artifactBackendConfig(tts.URL, image.URL)
	if _, err := New(context.Background(), cfg, advert); err != nil {
		t.Fatalf("New with the default (off) TTS identity check: %v", err)
	}

	cfg.RequireTTSModelInfo = true
	if _, err := New(context.Background(), cfg, advert); err == nil {
		t.Fatal("New accepted a TTS backend that does not list the route model_ref")
	}

	advert.ModelRef = "kokoro-v2"
	if _, err := New(context.Background(), cfg, advert); err != nil {
		t.Fatalf("New with a matching TTS model list: %v", err)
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
