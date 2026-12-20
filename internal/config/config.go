// Package config parses the agent's environment. Variable names and defaults
// are documented in .env.example and docs/INTERFACES.md.
package config

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Config is the fully resolved agent configuration.
type Config struct {
	ServerURL string
	Wallet    string

	GPUModel     string
	VRAMMB       uint64
	HasVRAM      bool
	AgentVersion string
	Enabled      []string

	// Registration identity. NodeID is stable across reconnects; PrivateKey
	// signs every registration and is never logged.
	NodeID          string
	PrivateKey      string
	SignatureDomain string

	HeartbeatSecs        int
	MaxConcurrentTasks   int
	InferenceTimeoutSecs int
	ProbeTimeoutMS       int

	// Catalog discovery. An empty CATALOG_URL still works: the agent falls back
	// to MODEL with version 1.0.0.
	CatalogURL         string
	CatalogRefreshSecs int
	VRAMHeadroomMB     uint64
	RequireModelInfo   bool
	// Free/chat models: the miner runs its own local OpenAI-compatible server.
	// LOCAL_API_BASE points at it (vLLM/llama.cpp/Strata/any compatible server).
	// An empty MODEL with LOCAL_API_BASE set means AUTO: pick a fitting catalog
	// chat variant automatically.
	LocalAPIBase string
	EngineName   string
	MaxContext   int
	// ModelEndpoints maps a model slug to its backend base URL, overriding the
	// shared TEI_URL/RERANK_URL/TTS_URL/IMAGE_URL. Format: `bge-m3=http://tei:80`.
	ModelEndpoints map[string]string

	TEIURL          string
	TEIHealthURL    string
	TEIModelID      string
	RerankURL       string
	RerankHealthURL string
	RerankModelID   string
	TTSURL          string
	TTSHealthURL    string
	ImageURL        string
	ImageHealthURL  string
	ImageModelID    string
	// RequireTTSModelInfo enables the best-effort Kokoro model check
	// (GET /v1/models). Kokoro-FastAPI has no /info equivalent, so this is
	// off by default; the image checkpoint check stays on with RequireModelInfo.
	RequireTTSModelInfo bool
}

// FromEnv loads configuration and validates it, returning an error instead of
// exiting so callers can log and shut down cleanly.
func FromEnv() (*Config, error) {
	localAPIBase := trimURL(envOptional("LOCAL_API_BASE"))
	// One GPU serves exactly one model. ENABLED_MODELS is the old name and is
	// still read so existing .env files keep working. With LOCAL_API_BASE set,
	// any catalog chat slug is accepted and an empty MODEL/AUTO selects the
	// first fitting catalog chat variant automatically.
	rawModel := envOptional("MODEL")
	if rawModel == "" {
		rawModel = envOptional("ENABLED_MODELS")
	}
	var enabled []string
	var err error
	switch {
	case rawModel == "" && localAPIBase != "":
		enabled = nil
	case rawModel == "":
		return nil, fmt.Errorf("MODEL is required: the one model this GPU serves " +
			"(bge-m3, bge-reranker-v2-m3, kokoro or sdxl)")
	case strings.EqualFold(rawModel, "auto") || rawModel == "*":
		if localAPIBase == "" {
			return nil, fmt.Errorf("MODEL=AUTO requires LOCAL_API_BASE (chat/free-model mode)")
		}
		enabled = nil
	case localAPIBase != "":
		enabled = parseLooseModels(rawModel)
		if len(enabled) != 1 {
			return nil, fmt.Errorf("MODEL must name exactly one model (one GPU serves one model), got %v; "+
				"run a separate node for each GPU", enabled)
		}
	default:
		enabled, err = parseModels(rawModel)
		if err != nil {
			return nil, err
		}
		if len(enabled) != 1 {
			return nil, fmt.Errorf("MODEL must name exactly one model (one GPU serves one model), got %v; "+
				"run a separate node for each GPU", enabled)
		}
	}

	modelEndpoints, err := parseModelEndpoints(envOptional("MODEL_ENDPOINTS"))
	if err != nil {
		return nil, err
	}

	serverURL, err := NormalizeServerURL(envOptional("SERVER_URL"))
	if err != nil {
		return nil, err
	}

	wallet := envOptional("WALLET")
	if wallet == "" {
		return nil, fmt.Errorf("WALLET is required (the address that earns points)")
	}
	privateKey := envOptional("MINER_PRIVATE_KEY")
	if privateKey == "" {
		return nil, fmt.Errorf("MINER_PRIVATE_KEY is required (it signs every registration)")
	}
	nodeID := envOptional("NODE_ID")
	if nodeID == "" {
		nodeID = defaultNodeID(wallet)
	}
	if err := validateNodeID(nodeID); err != nil {
		return nil, err
	}

	headroom := envOptionalUint64("VRAM_HEADROOM_MB")
	if envOptional("VRAM_HEADROOM_MB") == "" {
		headroom = 512
	}

	teiURL := trimURL(envString("TEI_URL", "http://embeddings:80"))
	rerankURL := trimURL(envString("RERANK_URL", "http://reranker:80"))
	ttsURL := trimURL(envString("TTS_URL", "http://tts:8880"))
	imageURL := trimURL(envString("IMAGE_URL", "http://image:7860"))

	cfg := &Config{
		ServerURL:       serverURL,
		Wallet:          wallet,
		NodeID:          nodeID,
		PrivateKey:      privateKey,
		SignatureDomain: envString("MINER_SIGNATURE_DOMAIN", "nexus-grid"),

		CatalogURL:         envString("CATALOG_URL", defaultCatalogURL(serverURL)),
		CatalogRefreshSecs: clampInt(envInt("CATALOG_REFRESH_SECS", 300), 30, 86_400),
		VRAMHeadroomMB:     headroom,
		RequireModelInfo:   envBool("REQUIRE_MODEL_INFO_MATCH", true),
		LocalAPIBase:       localAPIBase,
		EngineName:         envString("ENGINE", "openai-local"),
		MaxContext:         envInt("MAX_CONTEXT", 0),
		ModelEndpoints:     modelEndpoints,

		GPUModel:     envOptional("GPU_MODEL"),
		VRAMMB:       envOptionalUint64("VRAM_MB"),
		HasVRAM:      envOptional("VRAM_MB") != "",
		AgentVersion: envString("AGENT_VERSION", "0.1.0"),
		Enabled:      enabled,

		HeartbeatSecs:        clampInt(envInt("HEARTBEAT_SECS", 20), 5, 60),
		MaxConcurrentTasks:   clampInt(envInt("MAX_CONCURRENT_TASKS", 4), 1, 32),
		InferenceTimeoutSecs: clampInt(envInt("INFERENCE_TIMEOUT_SECS", 150), 10, 1_800),
		ProbeTimeoutMS:       clampInt(envInt("PROBE_TIMEOUT_MS", 3_000), 300, 30_000),

		TEIURL:          teiURL,
		TEIHealthURL:    envString("TEI_HEALTH_URL", teiURL+"/health"),
		TEIModelID:      envString("TEI_MODEL_ID", "BAAI/bge-m3"),
		RerankURL:       rerankURL,
		RerankHealthURL: envString("RERANK_HEALTH_URL", rerankURL+"/health"),
		RerankModelID:   envString("RERANK_MODEL_ID", "BAAI/bge-reranker-v2-m3"),
		TTSURL:          ttsURL,
		TTSHealthURL:    envString("TTS_HEALTH_URL", ttsURL+"/health"),
		ImageURL:        imageURL,
		ImageHealthURL:  envString("IMAGE_HEALTH_URL", imageURL+"/system_stats"),
		ImageModelID:    envString("IMAGE_MODEL_ID", "sd_xl_base_1.0.safetensors"),

		RequireTTSModelInfo: envBool("TTS_REQUIRE_MODEL_INFO_MATCH", false),
	}

	if strings.TrimSpace(cfg.Wallet) == "" {
		return nil, fmt.Errorf("WALLET must not be empty")
	}

	return cfg, nil
}

// Enabled reports whether a canonical model name is advertised.
func (c *Config) EnabledModel(model string) bool {
	for _, item := range c.Enabled {
		if item == model {
			return true
		}
	}
	return false
}

// TEIEmbedURL is the TEI embedding endpoint.
func (c *Config) TEIEmbedURL() string { return c.TEIURL + "/embed" }

// TEIRerankURL is the TEI cross-encoder endpoint.
func (c *Config) TEIRerankURL() string { return c.RerankURL + "/rerank" }

// TTSGenerateURL is the Kokoro-FastAPI speech endpoint.
func (c *Config) TTSGenerateURL() string { return c.TTSURL + "/v1/audio/speech" }

// ImageGenerateURL is the ComfyUI prompt submission endpoint.
func (c *Config) ImageGenerateURL() string { return c.ImageURL + "/prompt" }

func trimURL(s string) string {
	return strings.TrimRight(strings.TrimSpace(s), "/")
}

// nodeIDPattern mirrors the control plane's normalizeNodeID: the server
// registers the raw node_id but stores the normalized form, so an accepted
// NODE_ID must survive normalization unchanged or every v3 receipt fails the
// session node_id check. 4..128 chars of [A-Za-z0-9-_.:] pass through as-is.
var nodeIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{4,128}$`)

// validateNodeID rejects a NODE_ID the control plane would normalize into a
// different session identity than the one the agent signs receipts with.
func validateNodeID(nodeID string) error {
	if !nodeIDPattern.MatchString(nodeID) {
		return fmt.Errorf("NODE_ID %q is invalid: use 4-128 characters from [A-Za-z0-9-_.:] "+
			"(the control plane normalizes node ids, so anything else would never match your session)", nodeID)
	}
	return nil
}

// sanitizeNodeIDPart keeps only normalizeNodeID-safe characters.
func sanitizeNodeIDPart(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.' || r == ':' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// defaultNodeID gives a stable per-host identity when NODE_ID is not set.
// Container hostnames persist across restarts, so reconnects keep the same
// node identity instead of appearing as a new node. The host is sanitized so
// the generated default always passes validateNodeID.
func defaultNodeID(wallet string) string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "miner"
	}
	host = sanitizeNodeIDPart(strings.TrimSpace(host))
	if host == "" {
		host = "miner"
	}
	suffix := strings.TrimSpace(wallet)
	if len(suffix) > 8 {
		suffix = suffix[len(suffix)-8:]
	}
	suffix = sanitizeNodeIDPart(suffix)
	if suffix == "" {
		suffix = "node"
	}
	id := host + ":" + suffix
	if len(id) > 128 {
		id = id[:128]
	}
	return id
}

// parseModels accepts the historical aliases so existing .env files
// keep working, and rejects unknown tokens loudly.
func parseModels(raw string) ([]string, error) {
	var models []string
	seen := map[string]bool{}

	for _, item := range strings.Split(raw, ",") {
		normalized := strings.ToLower(strings.TrimSpace(item))
		if normalized == "" {
			continue
		}
		var canonical string
		switch normalized {
		case "bge", "bge-m3", "embedding", "embeddings":
			canonical = "bge-m3"
		case "bge-reranker-v2-m3", "bge-reranker", "reranker", "rerank", "cross-encoder":
			canonical = "bge-reranker-v2-m3"
		case "kokoro", "tts", "speech":
			canonical = "kokoro"
		case "sdxl", "stable-diffusion", "comfyui", "image", "images":
			canonical = "sdxl"
		default:
			return nil, fmt.Errorf("unknown MODEL %q "+
				"(use bge-m3, bge-reranker-v2-m3, kokoro or sdxl)", normalized)
		}
		if !seen[canonical] {
			seen[canonical] = true
			models = append(models, canonical)
		}
	}
	return models, nil
}

// parseLooseModels accepts arbitrary lower-cased catalog slugs for local
// OpenAI-compatible chat servers (one GPU still serves exactly one model).
func parseLooseModels(raw string) []string {
	var models []string
	seen := map[string]bool{}
	for _, item := range strings.Split(raw, ",") {
		normalized := strings.ToLower(strings.TrimSpace(item))
		if normalized == "" || seen[normalized] {
			continue
		}
		seen[normalized] = true
		models = append(models, normalized)
	}
	return models
}

// parseModelEndpoints accepts `slug=url,slug2=url2`. Slugs are lower-cased;
// URLs must be absolute HTTP(S).
func parseModelEndpoints(raw string) (map[string]string, error) {
	endpoints := map[string]string{}
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		slug, endpoint, found := strings.Cut(item, "=")
		slug = strings.ToLower(strings.TrimSpace(slug))
		endpoint = trimURL(endpoint)
		if !found || slug == "" || endpoint == "" {
			return nil, fmt.Errorf("MODEL_ENDPOINTS entry %q must be slug=url", item)
		}
		if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
			return nil, fmt.Errorf("MODEL_ENDPOINTS URL for %q must be http(s)", slug)
		}
		endpoints[slug] = endpoint
	}
	return endpoints, nil
}

// defaultCatalogURL turns the WebSocket URL into the public catalog endpoint:
// wss://host/ws/miner -> https://host/api/catalog.
func defaultCatalogURL(serverURL string) string {
	parsed, err := url.Parse(serverURL)
	if err != nil {
		return ""
	}
	switch parsed.Scheme {
	case "ws":
		parsed.Scheme = "http"
	case "wss":
		parsed.Scheme = "https"
	case "http", "https":
	default:
		return ""
	}
	parsed.Path = strings.TrimSuffix(parsed.Path, "/ws/miner") + "/api/catalog"
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

func envString(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return fallback
}

func envOptional(key string) string {
	return strings.TrimSpace(os.Getenv(key))
}

func envBool(key string, fallback bool) bool {
	v, ok := os.LookupEnv(key)
	if !ok {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func envInt(key string, fallback int) int {
	v, ok := os.LookupEnv(key)
	if !ok {
		return fallback
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return fallback
	}
	return n
}

func envOptionalUint64(key string) uint64 {
	v, ok := os.LookupEnv(key)
	if !ok {
		return 0
	}
	n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// minerPath is where every NEXUS GRID server accepts miner connections.
const minerPath = "/ws/miner"

// NormalizeServerURL accepts what a person would type and returns the miner
// WebSocket URL:
//
//	nexus.example.com             -> wss://nexus.example.com/ws/miner
//	https://nexus.example.com     -> wss://nexus.example.com/ws/miner
//	http://10.0.0.5:8000          -> ws://10.0.0.5:8000/ws/miner
//	wss://nexus.example.com/ws/miner (unchanged)
//
// A bare host defaults to TLS. Plain ws:// is only used when asked for.
func NormalizeServerURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("SERVER_URL is required: the network address, e.g. nexus.example.com")
	}
	if !strings.Contains(raw, "://") {
		raw = "wss://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("SERVER_URL %q is not a valid address", raw)
	}
	switch parsed.Scheme {
	case "wss", "ws":
	case "https":
		parsed.Scheme = "wss"
	case "http":
		parsed.Scheme = "ws"
	default:
		return "", fmt.Errorf("SERVER_URL %q: use a host name or an https:// / wss:// address", raw)
	}
	path := strings.TrimRight(parsed.Path, "/")
	if !strings.HasSuffix(path, minerPath) {
		path += minerPath
	}
	parsed.Path = path
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), nil
}
