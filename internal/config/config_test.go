package config

import (
	"reflect"
	"strings"
	"testing"
)

const testKey = "4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318"

func setEnv(t *testing.T, values map[string]string) {
	t.Helper()
	for key, value := range values {
		t.Setenv(key, value)
	}
}

func baseEnv() map[string]string {
	return map[string]string{
		"SERVER_URL":        "nexus.example.com",
		"WALLET":            "0xTEST000000000000000000000000000000000001",
		"MINER_PRIVATE_KEY": testKey,
		"MODEL":             "bge-m3",
	}
}

func TestFromEnvParsesAndClamps(t *testing.T) {
	env := baseEnv()
	for k, v := range map[string]string{
		"MODEL":                  "rerank",
		"HEARTBEAT_SECS":         "1",  // clamp to 5
		"MAX_CONCURRENT_TASKS":   "99", // clamp to 32
		"INFERENCE_TIMEOUT_SECS": "1",  // clamp to 10
		"TEI_URL":                "http://tei:80/",
	} {
		env[k] = v
	}
	setEnv(t, env)

	cfg, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if cfg.ServerURL != "wss://nexus.example.com/ws/miner" {
		t.Fatalf("server url = %q", cfg.ServerURL)
	}
	if cfg.CatalogURL != "https://nexus.example.com/api/catalog" {
		t.Fatalf("catalog url = %q", cfg.CatalogURL)
	}
	if !reflect.DeepEqual(cfg.Enabled, []string{"bge-reranker-v2-m3"}) {
		t.Fatalf("enabled = %v", cfg.Enabled)
	}
	if cfg.HeartbeatSecs != 5 || cfg.MaxConcurrentTasks != 32 || cfg.InferenceTimeoutSecs != 10 {
		t.Fatalf("clamps: heartbeat=%d concurrent=%d timeout=%d",
			cfg.HeartbeatSecs, cfg.MaxConcurrentTasks, cfg.InferenceTimeoutSecs)
	}
	if cfg.TEIURL != "http://tei:80" || cfg.TEIHealthURL != "http://tei:80/health" {
		t.Fatalf("TEI urls = %q / %q", cfg.TEIURL, cfg.TEIHealthURL)
	}
	if cfg.TEIEmbedURL() != "http://tei:80/embed" {
		t.Fatalf("TEI embed url = %q", cfg.TEIEmbedURL())
	}
}

func TestFromEnvRejectsBadValues(t *testing.T) {
	cases := []map[string]string{
		{"SERVER_URL": ""},
		{"SERVER_URL": "ftp://nexus.example.com"},
		{"WALLET": ""},
		{"MINER_PRIVATE_KEY": ""},
		{"MODEL": ""},
		{"MODEL": "not-a-model"},
		// One GPU serves one model.
		{"MODEL": "bge-m3,bge-reranker-v2-m3"},
		{"MODEL": "kokoro,sdxl"},
	}
	for _, override := range cases {
		env := baseEnv()
		for k, v := range override {
			env[k] = v
		}
		setEnv(t, env)
		if _, err := FromEnv(); err == nil {
			t.Fatalf("FromEnv accepted invalid config: %v", override)
		}
	}
}

func TestNormalizeServerURL(t *testing.T) {
	cases := map[string]string{
		"nexus.example.com":                "wss://nexus.example.com/ws/miner",
		"  nexus.example.com/  ":           "wss://nexus.example.com/ws/miner",
		"https://nexus.example.com":        "wss://nexus.example.com/ws/miner",
		"http://10.0.0.5:8000":             "ws://10.0.0.5:8000/ws/miner",
		"wss://nexus.example.com/ws/miner": "wss://nexus.example.com/ws/miner",
		"ws://127.0.0.1:8000/ws/miner/":    "ws://127.0.0.1:8000/ws/miner",
		"https://example.com/grid":         "wss://example.com/grid/ws/miner",
	}
	for in, want := range cases {
		got, err := NormalizeServerURL(in)
		if err != nil || got != want {
			t.Errorf("NormalizeServerURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestParseModelAliases(t *testing.T) {
	models, err := parseModels("BGE, embeddings , bge-m3")
	if err != nil {
		t.Fatalf("parseModels: %v", err)
	}
	if !reflect.DeepEqual(models, []string{"bge-m3"}) {
		t.Fatalf("models = %v", models)
	}

	// The artifact models are launch models now: aliases collapse onto the
	// catalog slug instead of failing.
	models, err = parseModels("kokoro, tts, speech")
	if err != nil {
		t.Fatalf("parseModels tts: %v", err)
	}
	if !reflect.DeepEqual(models, []string{"kokoro"}) {
		t.Fatalf("tts aliases = %v", models)
	}

	models, err = parseModels("SDXL, stable-diffusion, comfyui, image, images")
	if err != nil {
		t.Fatalf("parseModels image: %v", err)
	}
	if !reflect.DeepEqual(models, []string{"sdxl"}) {
		t.Fatalf("image aliases = %v", models)
	}

	models, err = parseModels("bge-reranker, reranker, cross-encoder, RERANK")
	if err != nil {
		t.Fatalf("parseModels reranker: %v", err)
	}
	if !reflect.DeepEqual(models, []string{"bge-reranker-v2-m3"}) {
		t.Fatalf("reranker aliases = %v", models)
	}

	if _, err := parseModels("bge-m3,llama"); err == nil {
		t.Fatal("unknown model alias must be rejected")
	}
}

func TestLegacyEnabledModelsStillReadForOneModel(t *testing.T) {
	env := baseEnv()
	env["MODEL"] = ""
	env["ENABLED_MODELS"] = "bge-m3"
	setEnv(t, env)
	cfg, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if !reflect.DeepEqual(cfg.Enabled, []string{"bge-m3"}) {
		t.Fatalf("enabled = %v", cfg.Enabled)
	}
	if cfg.TEIRerankURL() != "http://reranker:80/rerank" {
		t.Fatalf("TEI rerank url = %q", cfg.TEIRerankURL())
	}
}

func TestEnabledModel(t *testing.T) {
	cfg := &Config{Enabled: []string{"bge-m3"}}
	if !cfg.EnabledModel("bge-m3") || cfg.EnabledModel("bge-reranker-v2-m3") {
		t.Fatalf("EnabledModel is wrong for %v", cfg.Enabled)
	}
}

func TestFromEnvReadsArtifactBackends(t *testing.T) {
	env := baseEnv()
	env["MODEL"] = "tts"
	env["TTS_URL"] = "http://speech:8880/"
	env["IMAGE_URL"] = "http://painter:7860/"
	setEnv(t, env)

	cfg, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if !reflect.DeepEqual(cfg.Enabled, []string{"kokoro"}) {
		t.Fatalf("enabled = %v", cfg.Enabled)
	}
	if cfg.TTSURL != "http://speech:8880" || cfg.TTSHealthURL != "http://speech:8880/health" {
		t.Fatalf("TTS urls = %q / %q", cfg.TTSURL, cfg.TTSHealthURL)
	}
	if cfg.TTSGenerateURL() != "http://speech:8880/v1/audio/speech" {
		t.Fatalf("TTS generate url = %q", cfg.TTSGenerateURL())
	}
	// Kokoro has no /info; the family check is opt-in and off by default.
	if cfg.RequireTTSModelInfo {
		t.Fatal("TTS identity check must default to off")
	}

	// ComfyUI defaults to the prompt API on 7860 and probes /system_stats.
	if cfg.ImageURL != "http://painter:7860" || cfg.ImageHealthURL != "http://painter:7860/system_stats" {
		t.Fatalf("image urls = %q / %q", cfg.ImageURL, cfg.ImageHealthURL)
	}
	if cfg.ImageGenerateURL() != "http://painter:7860/prompt" {
		t.Fatalf("image generate url = %q", cfg.ImageGenerateURL())
	}
	if cfg.ImageModelID != "sd_xl_base_1.0.safetensors" {
		t.Fatalf("image model id = %q", cfg.ImageModelID)
	}
}

func TestFromEnvArtifactDefaults(t *testing.T) {
	env := baseEnv()
	env["MODEL"] = "image"
	setEnv(t, env)

	cfg, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if !reflect.DeepEqual(cfg.Enabled, []string{"sdxl"}) {
		t.Fatalf("enabled = %v", cfg.Enabled)
	}
	if cfg.TTSURL != "http://tts:8880" || cfg.TTSHealthURL != "http://tts:8880/health" {
		t.Fatalf("TTS defaults = %q / %q", cfg.TTSURL, cfg.TTSHealthURL)
	}
	if cfg.ImageURL != "http://image:7860" || cfg.ImageHealthURL != "http://image:7860/system_stats" {
		t.Fatalf("image defaults = %q / %q", cfg.ImageURL, cfg.ImageHealthURL)
	}

	env["TTS_REQUIRE_MODEL_INFO_MATCH"] = "true"
	setEnv(t, env)
	cfg, err = FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if !cfg.RequireTTSModelInfo {
		t.Fatal("TTS_REQUIRE_MODEL_INFO_MATCH=true was ignored")
	}
}

func TestFromEnvNodeIDValidation(t *testing.T) {
	// Valid: survives the control plane's normalizeNodeID unchanged.
	for _, id := range []string{"miner-01", "rig_a.1", "node:xyz", "abcd"} {
		t.Run("valid/"+id, func(t *testing.T) {
			env := baseEnv()
			env["NODE_ID"] = id
			setEnv(t, env)
			cfg, err := FromEnv()
			if err != nil {
				t.Fatalf("NODE_ID %q rejected: %v", id, err)
			}
			if cfg.NodeID != id {
				t.Fatalf("NodeID = %q, want %q", cfg.NodeID, id)
			}
		})
	}

	// Invalid: would be normalized by the control plane into a different
	// session identity, so every v3 receipt would fail the node_id check.
	for _, id := range []string{
		"ab",                     // too short (< 4)
		"has space and more",     // spaces stripped by normalizeNodeId
		"emoji-🔥-node",           // non-ASCII dropped
		"/slash/node-01",         // '/' dropped
		strings.Repeat("x", 129), // over the 128 cap (truncated server-side)
	} {
		t.Run("invalid/"+id, func(t *testing.T) {
			env := baseEnv()
			env["NODE_ID"] = id
			setEnv(t, env)
			if _, err := FromEnv(); err == nil {
				t.Fatalf("NODE_ID %q accepted, want error", id)
			}
		})
	}
}

func TestDefaultNodeIDAlwaysValid(t *testing.T) {
	for _, wallet := range []string{
		"0x1234567890AbCdEf",
		"0xTEST000000000000000000000000000000000001",
		"",
		"weird wallet 🔥",
	} {
		id := defaultNodeID(wallet)
		if err := validateNodeID(id); err != nil {
			t.Errorf("defaultNodeID(%q) = %q fails validation: %v", wallet, id, err)
		}
	}
}
