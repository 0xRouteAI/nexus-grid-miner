package engine

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/config"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/localaitest"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/protocol"
)

func chatPayload(t *testing.T, model string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"model":    model,
		"messages": []map[string]any{{"role": "user", "content": "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestExecuteRejectsMismatchedModel(t *testing.T) {
	srv := localaitest.New(localaitest.Options{})
	defer srv.Close()
	cfg := &config.Config{
		LocalAPIBase:         srv.URL,
		ProbeTimeoutMS:       2_000,
		InferenceTimeoutSecs: 10,
		Enabled:              []string{"qwen3-8b"},
	}
	e, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, _, errMsg := e.Execute(protocol.CapChat, "some-other-model",
		chatPayload(t, "some-other-model"), 0); errMsg == "" {
		t.Fatal("chat capability accepted a different model than the installed route")
	}
}

func TestExecuteRouteIsExact(t *testing.T) {
	srv := localaitest.New(localaitest.Options{})
	defer srv.Close()
	cfg := &config.Config{
		LocalAPIBase:         srv.URL,
		ProbeTimeoutMS:       2_000,
		InferenceTimeoutSecs: 10,
		Enabled:              []string{"custom-chat"},
	}
	e, err := New(context.Background(), cfg, protocol.ModelAdvert{
		Slug: "custom-chat", Version: "2.0.0",
		Capability: protocol.CapChat, Backend: "localai",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	adverts := e.ModelAdverts()
	if len(adverts) != 1 || adverts[0].Key() != "custom-chat@2.0.0" {
		t.Fatalf("adverts = %+v", adverts)
	}

	payload := chatPayload(t, "custom-chat")
	if _, _, errMsg := e.ExecuteRoute(protocol.CapChat, "custom-chat", "2.0.0",
		"localai", payload, 0); errMsg != "" {
		t.Fatalf("exact route failed: %s", errMsg)
	}
	if _, _, errMsg := e.ExecuteRoute(protocol.CapChat, "custom-chat", "1.0.0",
		"localai", payload, 0); errMsg == "" {
		t.Fatal("unknown version was accepted")
	}
	if _, _, errMsg := e.ExecuteRoute(protocol.CapTTS, "custom-chat", "2.0.0",
		"localai", payload, 0); errMsg == "" {
		t.Fatal("capability mismatch was accepted")
	}
	if _, _, errMsg := e.ExecuteRoute(protocol.CapChat, "custom-chat", "2.0.0",
		"other-backend", payload, 0); errMsg == "" {
		t.Fatal("backend mismatch was accepted")
	}
}
