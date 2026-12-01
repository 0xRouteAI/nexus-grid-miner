package wsclient

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/config"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/engine"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/gpu"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/localstate"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/protocol"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/teitest"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/gorilla/websocket"
)

func TestV3SignedResultAckAndReplay(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	wallet := strings.ToLower(crypto.PubkeyToAddress(key.PublicKey).Hex())
	privateKey := "0x" + hex.EncodeToString(crypto.FromECDSA(key))

	store, err := localstate.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer store.Close()

	var (
		mu       sync.Mutex
		results  []map[string]any
		acksSent int
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		var register map[string]any
		if err := conn.ReadJSON(&register); err != nil {
			return
		}
		if int(register["protocol_version"].(float64)) != protocol.ProtocolVersion {
			t.Errorf("register protocol_version = %v", register["protocol_version"])
		}
		_ = conn.WriteJSON(map[string]any{
			"type":             "registered",
			"reputation":       80,
			"heartbeat_secs":   20,
			"protocol_version": protocol.WireVersionV3,
		})

		_ = conn.WriteJSON(map[string]any{
			"type":        "task",
			"task_id":     "task-emb-1",
			"capability":  "embedding",
			"model":       "bge-m3",
			"version":     "1.0.0",
			"backend":     "tei-embed",
			"payload":     map[string]any{"input": []string{"hello"}},
			"deadline_ms": 15000,
		})

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			var frame map[string]any
			if err := conn.ReadJSON(&frame); err != nil {
				continue
			}
			if frame["type"] != "result" {
				continue
			}
			mu.Lock()
			results = append(results, frame)
			n := len(results)
			mu.Unlock()

			if n == 1 {
				if frame["signature"] == nil || frame["signature"] == "" {
					t.Errorf("first result missing signature: %+v", frame)
				}
				_ = conn.WriteJSON(map[string]any{
					"type":       "result_ack",
					"task_id":    "task-emb-1",
					"attempt_id": "task-emb-1",
					"accepted":   true,
				})
				mu.Lock()
				acksSent++
				mu.Unlock()
				// Drop the socket so the client reconnects and would replay if still pending.
				return
			}
		}
	}))
	defer srv.Close()

	tei := teitest.New(teitest.Options{})
	defer tei.Close()
	cfg := &config.Config{
		ServerURL:            "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/miner",
		Wallet:               wallet,
		PrivateKey:           privateKey,
		SignatureDomain:      "nexus-grid",
		NodeID:               "miner-01:testnode",
		TEIURL:               tei.URL,
		TEIHealthURL:         tei.URL + "/health",
		ProbeTimeoutMS:       2_000,
		Enabled:              []string{"bge-m3"},
		HeartbeatSecs:        60,
		MaxConcurrentTasks:   2,
		InferenceTimeoutSecs: 30,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	eng, err := engine.New(ctx, cfg)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}

	result, _ := RunOnce(ctx, cfg, gpu.Info{Model: "Test GPU", VRAMMB: 8192}, eng, store)
	if result.Outcome != Disconnected {
		t.Fatalf("outcome = %+v, want Disconnected", result)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(results) < 1 {
		t.Fatal("expected at least one signed result")
	}
	if acksSent != 1 {
		t.Fatalf("acksSent = %d", acksSent)
	}
	raw, _ := json.Marshal(results[0])
	var parsed protocol.ClientResult
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if parsed.AttemptID != "task-emb-1" || parsed.InputDigest == "" || parsed.Signature == "" {
		t.Fatalf("signed result = %+v", parsed)
	}

	receipt, ok, err := store.Receipt(context.Background(), "task-emb-1")
	if err != nil || !ok || receipt.Status != localstate.ReceiptAcked {
		t.Fatalf("receipt after ack = %+v, %v, %v", receipt, ok, err)
	}
}

func TestV3RejectedAckStopsReplay(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	wallet := strings.ToLower(crypto.PubkeyToAddress(key.PublicKey).Hex())
	privateKey := "0x" + hex.EncodeToString(crypto.FromECDSA(key))

	store, err := localstate.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer store.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		var register map[string]any
		if err := conn.ReadJSON(&register); err != nil {
			return
		}
		_ = conn.WriteJSON(map[string]any{
			"type":             "registered",
			"reputation":       80,
			"heartbeat_secs":   20,
			"protocol_version": protocol.WireVersionV3,
		})
		_ = conn.WriteJSON(map[string]any{
			"type":        "task",
			"task_id":     "task-bad",
			"capability":  "embedding",
			"model":       "bge-m3",
			"version":     "1.0.0",
			"backend":     "tei-embed",
			"payload":     map[string]any{"input": []string{"hello"}},
			"deadline_ms": 15000,
		})

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			var frame map[string]any
			if err := conn.ReadJSON(&frame); err != nil {
				continue
			}
			if frame["type"] != "result" {
				continue
			}
			_ = conn.WriteJSON(map[string]any{
				"type":       "result_ack",
				"task_id":    "task-bad",
				"attempt_id": "task-bad",
				"accepted":   false,
				"reason":     "output_digest_mismatch",
			})
			time.Sleep(50 * time.Millisecond)
			return
		}
	}))
	defer srv.Close()

	tei := teitest.New(teitest.Options{})
	defer tei.Close()
	cfg := &config.Config{
		ServerURL:            "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/miner",
		Wallet:               wallet,
		PrivateKey:           privateKey,
		SignatureDomain:      "nexus-grid",
		NodeID:               "miner-01:reject",
		TEIURL:               tei.URL,
		TEIHealthURL:         tei.URL + "/health",
		ProbeTimeoutMS:       2_000,
		Enabled:              []string{"bge-m3"},
		HeartbeatSecs:        60,
		MaxConcurrentTasks:   2,
		InferenceTimeoutSecs: 30,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	eng, err := engine.New(ctx, cfg)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}

	_, _ = RunOnce(ctx, cfg, gpu.Info{Model: "Test GPU", VRAMMB: 8192}, eng, store)

	receipt, ok, err := store.Receipt(context.Background(), "task-bad")
	if err != nil || !ok {
		t.Fatalf("receipt = %+v, %v, %v", receipt, ok, err)
	}
	if receipt.Status != localstate.ReceiptRejected || receipt.ErrorCode != "output_digest_mismatch" {
		t.Fatalf("rejected receipt = %+v", receipt)
	}
	pending, err := store.PendingReceipts(context.Background(), 0)
	if err != nil {
		t.Fatalf("PendingReceipts: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending after reject = %+v", pending)
	}
}
