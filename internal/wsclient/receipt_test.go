package wsclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/config"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/engine"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/gpu"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/protocol"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/signing"
	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
)

// fakeChatServer is a minimal OpenAI-compatible local engine: /v1/models for
// the health probe, SSE streaming for chat completions.
func fakeChatServer(content string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"test-model"}]}`))
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			chunk, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{"delta": map[string]any{"content": content}}},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
			done, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{},
				"usage":   map[string]any{"prompt_tokens": 7, "completion_tokens": 2, "total_tokens": 9},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", done)
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
}

// TestRunOnceSignsV3Receipt drives one chat task through the real socket at
// negotiated wire v3: the result must carry a receipt whose signature
// recovers to the miner wallet and whose digests match the raw task payload
// and the canonical result bytes exactly as they travelled on the wire —
// including content with <, >, & and CJK, which is where naive
// re-serialization (Go HTML escaping / JS key order) silently breaks.
func TestRunOnceSignsV3Receipt(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	wallet := strings.ToLower(crypto.PubkeyToAddress(key.PublicKey).Hex())
	privateKey := "0x" + hex.EncodeToString(crypto.FromECDSA(key))

	const content = "你好 <b>&amp;</b> world — a<b>&"
	chat := fakeChatServer(content)
	defer chat.Close()

	// The task payload goes on the wire as this exact byte string; the agent
	// must digest these bytes, not a re-serialization of them.
	payloadJSON := `{"messages":[{"content":"Say hello","role":"user"}],"model":"test-model","stream":true}`

	type captured struct {
		register protocol.Register
		result   protocol.ClientResult
		rawFrame []byte
	}
	results := make(chan captured, 1)
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))

		var register protocol.Register
		if err := conn.ReadJSON(&register); err != nil {
			return
		}
		if register.ProtocolVersion != protocol.ProtocolVersion {
			t.Errorf("register protocol_version = %d, want %d", register.ProtocolVersion, protocol.ProtocolVersion)
			return
		}
		if err := conn.WriteJSON(map[string]any{
			"type":             "registered",
			"protocol_version": 3,
			"reputation":       80,
			"heartbeat_secs":   20,
		}); err != nil {
			return
		}

		task := fmt.Sprintf(`{"type":"task","task_id":"task-chat-1","capability":"chat",`+
			`"model":"test-model","version":"q4_k_m","backend":"openai-chat",`+
			`"payload":%s,"deadline_ms":15000}`, payloadJSON)
		if err := conn.WriteMessage(websocket.TextMessage, []byte(task)); err != nil {
			return
		}

		// Read frames until the result; skip task_chunk deltas.
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(raw, &env)
			if env.Type != "result" {
				continue
			}
			var reply protocol.ClientResult
			if err := json.Unmarshal(raw, &reply); err != nil {
				return
			}
			results <- captured{register: register, result: reply, rawFrame: raw}
			// Ack it the way the control plane does after durable accept.
			_ = conn.WriteJSON(map[string]any{
				"type": "result_ack", "task_id": "task-chat-1",
				"attempt_id": "task-chat-1", "accepted": true,
			})
			return
		}
	}))
	defer wsServer.Close()

	cfg := &config.Config{
		ServerURL:            "ws" + strings.TrimPrefix(wsServer.URL, "http") + "/ws/miner",
		Wallet:               wallet,
		PrivateKey:           privateKey,
		SignatureDomain:      "nexus-grid",
		NodeID:               "miner-01",
		LocalAPIBase:         chat.URL,
		HeartbeatSecs:        20,
		MaxConcurrentTasks:   4,
		InferenceTimeoutSecs: 150,
		ProbeTimeoutMS:       2_000,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	eng, err := engine.New(ctx, cfg, protocol.ModelAdvert{
		Slug: "test-model", Version: "q4_k_m",
		Capability: protocol.CapChat, Backend: "openai-chat", ModelRef: "test-model",
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}

	done := make(chan Result, 1)
	go func() {
		result, _ := RunOnce(ctx, cfg, gpu.Info{Model: "Test GPU", VRAMMB: 32768}, eng)
		done <- result
	}()

	var capFrame captured
	select {
	case capFrame = <-results:
	case <-time.After(15 * time.Second):
		t.Fatal("no result frame from the agent")
	}

	reply := capFrame.result
	if !reply.OK || reply.TaskID != "task-chat-1" || reply.Error != "" {
		t.Fatalf("reply = %+v", reply)
	}

	// Receipt fields must be present and bound to this task.
	if reply.AttemptID != "task-chat-1" || reply.Model != "test-model" ||
		reply.Version != "q4_k_m" || reply.Backend != "openai-chat" ||
		reply.NodeID != "miner-01" || reply.Nonce == "" || reply.IssuedAt == "" || reply.Signature == "" {
		t.Fatalf("receipt fields missing/wrong: %+v", reply)
	}

	// Input digest covers the raw payload bytes as sent.
	if want := signing.DigestSHA256([]byte(payloadJSON)); reply.InputDigest != want {
		t.Errorf("input_digest = %q, want %q", reply.InputDigest, want)
	}

	// Output digest covers the canonical result bytes: recompute from the
	// decoded result value and compare, and also verify the frame carried
	// those bytes verbatim (no HTML escaping of <>& in the raw frame).
	resultMap := map[string]any{"content": content, "role": "assistant",
		"usage": map[string]any{"completion_tokens": 2, "prompt_tokens": 7, "total_tokens": 9}}
	canonical, err := protocol.CanonicalJSON(resultMap)
	if err != nil {
		t.Fatal(err)
	}
	if want := signing.DigestSHA256(canonical); reply.OutputDigest != want {
		t.Errorf("output_digest = %q, want %q (canonical %s)", reply.OutputDigest, want, canonical)
	}
	if !strings.Contains(string(capFrame.rawFrame), string(canonical)) {
		t.Errorf("raw frame does not embed canonical result bytes verbatim\nframe: %s\ncanonical: %s", capFrame.rawFrame, canonical)
	}
	if strings.Contains(string(capFrame.rawFrame), `\u003c`) || strings.Contains(string(capFrame.rawFrame), `\u003e`) || strings.Contains(string(capFrame.rawFrame), `\u0026`) {
		t.Errorf("raw frame HTML-escaped <>&: %s", capFrame.rawFrame)
	}

	// Signature must recover to the wallet over the exact §4.3 message.
	issuedAt, err := time.Parse(time.RFC3339, reply.IssuedAt)
	if err != nil {
		t.Fatalf("parse issued_at: %v", err)
	}
	message := signing.ReceiptMessage("nexus-grid", wallet, reply.NodeID, reply.AttemptID, reply.TaskID,
		reply.InputDigest, reply.OutputDigest, reply.Model, reply.Version, reply.Backend, reply.Nonce, issuedAt)
	sig, err := hex.DecodeString(strings.TrimPrefix(reply.Signature, "0x"))
	if err != nil || len(sig) != 65 {
		t.Fatalf("signature decode: %v len=%d", err, len(sig))
	}
	sig[64] -= 27
	pub, err := crypto.SigToPub(accounts.TextHash([]byte(message)), sig)
	if err != nil {
		t.Fatalf("recover signer: %v", err)
	}
	if got := strings.ToLower(crypto.PubkeyToAddress(*pub).Hex()); got != wallet {
		t.Errorf("recovered signer = %s, want %s", got, wallet)
	}
	if !common.IsHexAddress(wallet) {
		t.Fatal("wallet not hex address")
	}
	// Sanity: sha256 helper parity with the raw byte digest.
	sum := sha256.Sum256([]byte(payloadJSON))
	if reply.InputDigest != "sha256:"+hex.EncodeToString(sum[:]) {
		t.Errorf("input_digest sha256 parity failed")
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunOnce did not exit")
	}
}

// TestRunOnceUnsignedAtV2 asserts the legacy path stays legacy: when the
// server negotiates v2, results carry no receipt fields at all.
func TestRunOnceUnsignedAtV2(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	wallet := strings.ToLower(crypto.PubkeyToAddress(key.PublicKey).Hex())
	privateKey := "0x" + hex.EncodeToString(crypto.FromECDSA(key))

	chat := fakeChatServer("legacy hello")
	defer chat.Close()

	results := make(chan protocol.ClientResult, 1)
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
		var register protocol.Register
		if err := conn.ReadJSON(&register); err != nil {
			return
		}
		_ = conn.WriteJSON(map[string]any{
			"type": "registered", "protocol_version": 2,
			"reputation": 80, "heartbeat_secs": 20,
		})
		task := map[string]any{
			"type": "task", "task_id": "task-chat-v2", "capability": "chat",
			"model": "test-model", "version": "q4_k_m", "backend": "openai-chat",
			"payload":     map[string]any{"model": "test-model", "messages": []any{map[string]any{"role": "user", "content": "hi"}}, "stream": true},
			"deadline_ms": 15000,
		}
		if err := conn.WriteJSON(task); err != nil {
			return
		}
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(raw, &env)
			if env.Type != "result" {
				continue
			}
			var reply protocol.ClientResult
			if err := json.Unmarshal(raw, &reply); err != nil {
				return
			}
			// The raw frame must not mention any receipt field.
			for _, field := range []string{`"attempt_id"`, `"input_digest"`, `"output_digest"`, `"nonce"`, `"signature"`} {
				if strings.Contains(string(raw), field) {
					t.Errorf("v2-negotiated result carries receipt field %s: %s", field, raw)
				}
			}
			results <- reply
			return
		}
	}))
	defer wsServer.Close()

	cfg := &config.Config{
		ServerURL:            "ws" + strings.TrimPrefix(wsServer.URL, "http") + "/ws/miner",
		Wallet:               wallet,
		PrivateKey:           privateKey,
		SignatureDomain:      "nexus-grid",
		NodeID:               "miner-01",
		LocalAPIBase:         chat.URL,
		HeartbeatSecs:        20,
		MaxConcurrentTasks:   4,
		InferenceTimeoutSecs: 150,
		ProbeTimeoutMS:       2_000,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng, err := engine.New(ctx, cfg, protocol.ModelAdvert{
		Slug: "test-model", Version: "q4_k_m",
		Capability: protocol.CapChat, Backend: "openai-chat", ModelRef: "test-model",
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	done := make(chan Result, 1)
	go func() {
		result, _ := RunOnce(ctx, cfg, gpu.Info{Model: "Test GPU", VRAMMB: 32768}, eng)
		done <- result
	}()

	select {
	case reply := <-results:
		if !reply.OK || reply.Signature != "" || reply.AttemptID != "" {
			t.Fatalf("v2 reply must be unsigned: %+v", reply)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no result frame from the agent")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunOnce did not exit")
	}
}
