package wsclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/config"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/engine"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/fakemedia"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/gpu"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/protocol"
	"github.com/gorilla/websocket"
)

// TestRunOnceCompletesArtifactTask drives one full artifact task through the
// real socket: the server sends a task with an upload target, the agent
// synthesises the audio, PUTs the bytes and answers with artifact metadata.
func TestRunOnceCompletesArtifactTask(t *testing.T) {
	audio := fakemedia.DefaultAudio
	tts := fakemedia.TTS(fakemedia.Options{ModelID: "kokoro", Bytes: audio})
	defer tts.Close()

	uploaded := make(chan []byte, 1)
	uploadedType := make(chan string, 1)
	uploadMethod := make(chan string, 1)
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		uploadMethod <- r.Method
		uploadedType <- r.Header.Get("Content-Type")
		uploaded <- body
		w.WriteHeader(http.StatusOK)
	}))
	defer store.Close()

	results := make(chan protocol.ClientResult, 1)
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))

		var register protocol.Register
		if err := conn.ReadJSON(&register); err != nil {
			return
		}
		if len(register.ModelVersions) != 1 ||
			register.ModelVersions[0].Key() != "kokoro@1.0.0" {
			t.Errorf("register model_versions = %+v", register.ModelVersions)
			return
		}
		if err := conn.WriteJSON(map[string]any{
			"type":           "registered",
			"reputation":     80,
			"heartbeat_secs": 20,
		}); err != nil {
			return
		}

		task := map[string]any{
			"type":        "task",
			"task_id":     "task-tts-1",
			"capability":  protocol.CapTTS,
			"model":       protocol.ModelTTS,
			"version":     "1.0.0",
			"backend":     "kokoro",
			"payload":     map[string]any{"text": "hello from the grid", "voice": "af_heart"},
			"deadline_ms": 15000,
			"upload": map[string]any{
				"url":       store.URL + "/jobs/task-tts-1.wav",
				"headers":   map[string]string{"Content-Type": "audio/wav"},
				"max_bytes": 1 << 20,
			},
		}
		if err := conn.WriteJSON(task); err != nil {
			return
		}

		var reply protocol.ClientResult
		if err := conn.ReadJSON(&reply); err != nil {
			return
		}
		results <- reply
	}))
	defer wsServer.Close()

	cfg := &config.Config{
		ServerURL:            "ws" + strings.TrimPrefix(wsServer.URL, "http") + "/ws/miner",
		Wallet:               "0xTEST000000000000000000000000000000000001",
		TTSURL:               tts.URL,
		TTSHealthURL:         tts.URL + "/health",
		TTSModelID:           "kokoro",
		RequireModelInfo:     true,
		ProbeTimeoutMS:       2_000,
		Enabled:              []string{protocol.ModelTTS},
		HeartbeatSecs:        20,
		MaxConcurrentTasks:   4,
		InferenceTimeoutSecs: 150,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	eng, err := engine.New(ctx, cfg, protocol.ModelAdvert{
		Slug: protocol.ModelTTS, Version: "1.0.0",
		Capability: protocol.CapTTS, Backend: "kokoro", ModelRef: "kokoro",
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}

	done := make(chan Result, 1)
	go func() {
		result, _ := RunOnce(ctx, cfg, gpu.Info{Model: "Test GPU", VRAMMB: 1024}, eng)
		done <- result
	}()

	var reply protocol.ClientResult
	select {
	case reply = <-results:
	case <-time.After(10 * time.Second):
		t.Fatal("no result frame from the agent")
	}

	if !reply.OK || reply.TaskID != "task-tts-1" || reply.Error != "" {
		t.Fatalf("reply = %+v", reply)
	}
	if reply.Artifact == nil {
		t.Fatalf("reply has no artifact: %+v", reply)
	}
	if reply.Artifact.Mime != "audio/wav" || reply.Artifact.Bytes != int64(len(audio)) {
		t.Fatalf("artifact = %+v", reply.Artifact)
	}
	sum := sha256.Sum256(audio)
	if reply.Artifact.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("artifact sha256 = %q, want %q",
			reply.Artifact.SHA256, hex.EncodeToString(sum[:]))
	}
	if reply.Result != nil {
		t.Fatalf("artifact reply also carries an inline result: %v", reply.Result)
	}

	if method := <-uploadMethod; method != http.MethodPut {
		t.Fatalf("upload method = %s, want PUT", method)
	}
	if contentType := <-uploadedType; contentType != "audio/wav" {
		t.Fatalf("upload content type = %q", contentType)
	}
	body := <-uploaded
	if string(body) != string(audio) {
		t.Fatalf("uploaded %d bytes, want %d", len(body), len(audio))
	}
	if sum := sha256.Sum256(body); hex.EncodeToString(sum[:]) != reply.Artifact.SHA256 {
		t.Fatalf("uploaded bytes do not match the reported sha256")
	}

	// Closing the server ends RunOnce; it must not report a disconnect bug.
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunOnce did not exit")
	}
}

// TestRunOnceCompletesComfyImageTask is the image-side counterpart: a task
// arrives with an upload target, the agent runs the ComfyUI workflow, fetches
// the PNG through /view and replies with artifact metadata.
func TestRunOnceCompletesComfyImageTask(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nunique-image-bytes")
	comfy := fakemedia.ComfyUI(fakemedia.Options{
		ModelID: "sd_xl_base_1.0.safetensors",
		Bytes:   png,
	})
	defer comfy.Close()

	uploaded := make(chan []byte, 1)
	uploadedType := make(chan string, 1)
	uploadMethod := make(chan string, 1)
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		uploadMethod <- r.Method
		uploadedType <- r.Header.Get("Content-Type")
		uploaded <- body
		w.WriteHeader(http.StatusOK)
	}))
	defer store.Close()

	results := make(chan protocol.ClientResult, 1)
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))

		var register protocol.Register
		if err := conn.ReadJSON(&register); err != nil {
			return
		}
		if len(register.ModelVersions) != 1 ||
			register.ModelVersions[0].Key() != "sdxl@1.0.0" {
			t.Errorf("register model_versions = %+v", register.ModelVersions)
			return
		}
		if err := conn.WriteJSON(map[string]any{
			"type":           "registered",
			"reputation":     80,
			"heartbeat_secs": 20,
		}); err != nil {
			return
		}

		task := map[string]any{
			"type":        "task",
			"task_id":     "task-img-1",
			"capability":  protocol.CapImage,
			"model":       protocol.ModelImage,
			"version":     "1.0.0",
			"backend":     "comfyui",
			"payload":     map[string]any{"prompt": "a lighthouse at dusk", "width": 1024, "height": 1024, "steps": 30},
			"deadline_ms": 15000,
			"upload": map[string]any{
				"url":       store.URL + "/jobs/task-img-1.png",
				"headers":   map[string]string{"Content-Type": "image/png"},
				"max_bytes": 1 << 20,
			},
		}
		if err := conn.WriteJSON(task); err != nil {
			return
		}

		var reply protocol.ClientResult
		if err := conn.ReadJSON(&reply); err != nil {
			return
		}
		results <- reply
	}))
	defer wsServer.Close()

	cfg := &config.Config{
		ServerURL:            "ws" + strings.TrimPrefix(wsServer.URL, "http") + "/ws/miner",
		Wallet:               "0xTEST000000000000000000000000000000000001",
		NodeID:               "node-1",
		ImageURL:             comfy.URL,
		ImageHealthURL:       comfy.URL + "/system_stats",
		ImageModelID:         "sd_xl_base_1.0.safetensors",
		RequireModelInfo:     true,
		ProbeTimeoutMS:       2_000,
		Enabled:              []string{protocol.ModelImage},
		HeartbeatSecs:        20,
		MaxConcurrentTasks:   4,
		InferenceTimeoutSecs: 150,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	eng, err := engine.New(ctx, cfg, protocol.ModelAdvert{
		Slug: protocol.ModelImage, Version: "1.0.0",
		Capability: protocol.CapImage, Backend: "comfyui",
		ModelRef: "sd_xl_base_1.0.safetensors",
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}

	done := make(chan Result, 1)
	go func() {
		result, _ := RunOnce(ctx, cfg, gpu.Info{Model: "Test GPU", VRAMMB: 1024}, eng)
		done <- result
	}()

	var reply protocol.ClientResult
	select {
	case reply = <-results:
	case <-time.After(10 * time.Second):
		t.Fatal("no result frame from the agent")
	}

	if !reply.OK || reply.TaskID != "task-img-1" || reply.Error != "" || reply.Artifact == nil {
		t.Fatalf("reply = %+v", reply)
	}
	if reply.Artifact.Mime != "image/png" || reply.Artifact.Bytes != int64(len(png)) ||
		reply.Artifact.SHA256 != sha256Hex(png) {
		t.Fatalf("artifact = %+v", reply.Artifact)
	}

	if method := <-uploadMethod; method != http.MethodPut {
		t.Fatalf("upload method = %s, want PUT", method)
	}
	if contentType := <-uploadedType; contentType != "image/png" {
		t.Fatalf("upload content type = %q", contentType)
	}
	if body := <-uploaded; string(body) != string(png) {
		t.Fatalf("uploaded %d bytes, want %d", len(body), len(png))
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunOnce did not exit")
	}
}

// sha256Hex is the wsclient-side digest helper for artifact assertions.
func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
