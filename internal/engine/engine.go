// Package engine routes a server task to a local inference backend.
package engine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/catalogclient"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/config"
	"github.com/0xRouteAI/nexus-grid-miner/agent-go/internal/protocol"
)

const (
	// DefaultArtifactMaxBytes caps an uploaded product when the server does not
	// set upload.max_bytes. Generating more than this is wasted GPU time.
	DefaultArtifactMaxBytes = 50 << 20

	mimeAudioWAV = "audio/wav"
	mimeImagePNG = "image/png"

	// Kokoro-FastAPI is OpenAI-compatible: the agent always asks for WAV at
	// speed 1.0. The model id comes from the route's catalog model_ref.
	ttsAudioFormat   = "wav"
	ttsDefaultSpeed  = 1.0
	ttsSpeechPath    = "/v1/audio/speech"
	ttsModelListPath = "/v1/models"

	// ComfyUI exposes the API-format prompt graph, history and view routes.
	comfyPromptPath     = "/prompt"
	comfyHistoryPath    = "/history/"
	comfyViewPath       = "/view"
	comfyQueuePath      = "/queue"
	comfyInterruptPath  = "/interrupt"
	comfyCheckpointNode = "/object_info/CheckpointLoaderSimple"

	// imagePollInterval is how often the agent asks ComfyUI for the result.
	imagePollInterval = 750 * time.Millisecond

	// maxComfyJSONBytes bounds a ComfyUI JSON response (history can list every
	// prompt the server ran this session).
	maxComfyJSONBytes = 4 << 20

	maxTTSTextRunes    = 8192
	maxTTSVoiceRunes   = 128
	maxImagePromptRune = 4000

	minImageDimension     = 64
	maxImageDimension     = 2048
	defaultImageDimension = 1024
	minImageSteps         = 1
	maxImageSteps         = 100
	defaultImageSteps     = 30
)

// route is one healthy `slug@version` this agent can execute.
type route struct {
	Advert   protocol.ModelAdvert
	Endpoint string
	Health   string
}

// Engine owns the HTTP client and the set of healthy capabilities.
type Engine struct {
	cfg          *config.Config
	client       *http.Client
	capabilities []string
	routes       map[string]route
}

// New probes exact model routes (in real mode) and keeps the healthy ones.
// Adverts normally come from the server catalog; when omitted the agent
// falls back to the launch model selected by MODEL at version 1.0.0.
// An agent with no healthy route is a hard error.
func New(ctx context.Context, cfg *config.Config, adverts ...protocol.ModelAdvert) (*Engine, error) {
	timeoutSecs := cfg.InferenceTimeoutSecs
	if timeoutSecs < 10 {
		timeoutSecs = 10
	}
	client := &http.Client{Timeout: time.Duration(timeoutSecs) * time.Second}

	e := &Engine{cfg: cfg, client: client, routes: map[string]route{}}

	if len(adverts) == 0 {
		adverts = catalogclient.DefaultAdverts(cfg.Enabled)
	}

	for _, advert := range adverts {
		advert.Slug = strings.ToLower(strings.TrimSpace(advert.Slug))
		advert.Version = strings.TrimSpace(advert.Version)
		advert.Capability = strings.TrimSpace(advert.Capability)
		advert.Backend = strings.TrimSpace(advert.Backend)
		if advert.Slug == "" || advert.Version == "" || advert.Capability == "" {
			slog.Warn("skipping invalid model advert", "advert", advert)
			continue
		}

		endpoint, healthURL, ok := e.endpointFor(advert)
		if !ok {
			slog.Warn("no endpoint configured for model", "model", advert.Key(),
				"capability", advert.Capability)
			continue
		}
		if !e.probe(ctx, true, healthURL) {
			slog.Warn("model backend health probe failed",
				"model", advert.Key(), "health", healthURL)
			continue
		}
		// Health alone proves the port answers; a model identity check proves
		// it serves the model the catalog expects. Without this an operator
		// could advertise bge-m3 while running a different checkpoint.
		if e.shouldVerifyModelInfo(advert.Capability) {
			if err := e.verifyModelInfo(ctx, advert, endpoint); err != nil {
				slog.Warn("model identity check failed",
					"model", advert.Key(), "endpoint", endpoint, "err", err)
				continue
			}
		}
		key := advert.Key()
		if _, duplicate := e.routes[key]; duplicate {
			continue
		}
		e.routes[key] = route{Advert: advert, Endpoint: endpoint, Health: healthURL}
	}

	// Embedding, rerank, TTS, image and chat are advertised only when an exact
	// version is healthy.
	for _, capability := range []string{
		protocol.CapEmbedding, protocol.CapRerank, protocol.CapTTS, protocol.CapImage, protocol.CapChat,
	} {
		if e.capabilityHealthy(capability) {
			name := canonicalModelForCapability(capability)
			if name == "" {
				name = capability
			}
			e.capabilities = append(e.capabilities, name)
		}
	}

	if len(e.capabilities) == 0 {
		return nil, fmt.Errorf(
			"no inference capability is available: check that the model backends are running and " +
				"that MODEL_ENDPOINTS and the health URLs are correct",
		)
	}

	return e, nil
}

// Capabilities returns the legacy canonical model names.
func (e *Engine) Capabilities() []string { return e.capabilities }

// ModelAdverts returns the exact `slug@version` routes this agent serves.
func (e *Engine) ModelAdverts() []protocol.ModelAdvert {
	keys := make([]string, 0, len(e.routes))
	for key := range e.routes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]protocol.ModelAdvert, 0, len(keys))
	for _, key := range keys {
		out = append(out, e.routes[key].Advert)
	}
	return out
}

// RoutesHealthy re-probes every advertised route's health endpoint. The supervisor rebuilds the engine (dropping dead routes)
// when this turns false, so a crashed TEI stops receiving work instead of
// failing tasks and losing reputation.
func (e *Engine) RoutesHealthy(ctx context.Context) bool {
	for _, r := range e.routes {
		if r.Health != "" && !e.probe(ctx, true, r.Health) {
			return false
		}
	}
	return true
}

// AdvertSignature is a stable string for "what this engine serves", used to
// detect that a rebuild changed the advert set and a re-registration is due.
func AdvertSignature(adverts []protocol.ModelAdvert) string {
	keys := make([]string, 0, len(adverts))
	for _, advert := range adverts {
		keys = append(keys, advert.Key()+"|"+advert.Capability+"|"+advert.Backend)
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

func (e *Engine) capabilityHealthy(capability string) bool {
	// Legacy deployments and tests may have only the canonical capability
	// list; the exact routes are layered on top rather than replacing it.
	if canonical := canonicalModelForCapability(capability); canonical != "" && e.has(canonical) {
		return true
	}
	for _, candidate := range e.routes {
		if candidate.Advert.Capability == capability {
			return true
		}
	}
	return false
}

// endpointFor maps a route to its backend base URL. MODEL_ENDPOINTS lets one
// GPU host several models behind different TEI containers.
func (e *Engine) endpointFor(advert protocol.ModelAdvert) (string, string, bool) {
	endpoint := ""
	health := ""
	switch advert.Capability {
	case protocol.CapEmbedding:
		endpoint, health = e.cfg.TEIURL, e.cfg.TEIHealthURL
	case protocol.CapRerank:
		endpoint, health = e.cfg.RerankURL, e.cfg.RerankHealthURL
	case protocol.CapTTS:
		endpoint, health = e.cfg.TTSURL, e.cfg.TTSHealthURL
	case protocol.CapImage:
		endpoint, health = e.cfg.ImageURL, e.cfg.ImageHealthURL
	case protocol.CapChat:
		if e.cfg.LocalAPIBase == "" {
			return "", "", false
		}
		endpoint, health = e.cfg.LocalAPIBase, e.cfg.LocalAPIBase+"/v1/models"
	default:
		return "", "", false
	}
	if override := e.cfg.ModelEndpoints[advert.Slug]; override != "" {
		endpoint = override
		if advert.Capability == protocol.CapChat {
			health = override + "/v1/models"
		} else {
			health = override + "/health"
		}
	}
	return endpoint, health, true
}

// verifyModelInfo checks the backend-specific identity endpoint against the
// catalog's model_ref (or the TEI_*/IMAGE_MODEL_ID default when the catalog
// omits it): TEI and image backends report their loaded checkpoint, while the
// TTS check is the optional /v1/models family check.
func (e *Engine) verifyModelInfo(ctx context.Context, advert protocol.ModelAdvert, endpoint string) error {
	switch advert.Capability {
	case protocol.CapTTS:
		return e.verifyTTSModel(ctx, advert, endpoint)
	case protocol.CapImage:
		return e.verifyImageModel(ctx, advert, endpoint)
	case protocol.CapChat:
		// The local model name is operator configured (vLLM --served-model-name,
		// llama.cpp alias, ...). Health already checks GET /v1/models; do not
		// require it to equal a HuggingFace repo id from the catalog.
		return nil
	}

	expected := strings.TrimSpace(advert.ModelRef)
	if expected == "" {
		expected = e.expectedModelRef(advert.Capability)
	}
	if expected == "" {
		return nil // unknown capability: the health probe is the only contract
	}

	probeCtx, cancel := context.WithTimeout(ctx, time.Duration(e.cfg.ProbeTimeoutMS)*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet,
		strings.TrimRight(endpoint, "/")+"/info", nil)
	if err != nil {
		return fmt.Errorf("build TEI /info request: %w", err)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("calling TEI /info: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return fmt.Errorf("reading TEI /info: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("TEI /info returned HTTP %d: %s",
			resp.StatusCode, protocol.Truncate(string(raw), 200))
	}
	var info struct {
		ModelID string `json:"model_id"`
		ID      string `json:"id"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return fmt.Errorf("TEI /info is not valid JSON: %w", err)
	}
	got := strings.TrimSpace(info.ModelID)
	if got == "" {
		got = strings.TrimSpace(info.ID)
	}
	if got == "" {
		return fmt.Errorf("TEI /info did not report a model id")
	}
	if !strings.EqualFold(got, expected) {
		return fmt.Errorf("TEI serves %q, catalog expects %q", got, expected)
	}
	return nil
}

// shouldVerifyModelInfo decides whether a capability gets an identity check.
// Kokoro-FastAPI has no /info equivalent, so its check is opt-in.
func (e *Engine) shouldVerifyModelInfo(capability string) bool {
	if !e.cfg.RequireModelInfo {
		return false
	}
	if capability == protocol.CapTTS {
		return e.cfg.RequireTTSModelInfo
	}
	return true
}

// verifyTTSModel is the best-effort identity check: GET /v1/models must list
// the route's catalog model_ref ("kokoro", "qwen3-tts", ...). It proves the
// endpoint serves that model id, not the exact weight hash, which is why it is
// opt-in (TTS_REQUIRE_MODEL_INFO_MATCH).
func (e *Engine) verifyTTSModel(ctx context.Context, advert protocol.ModelAdvert, endpoint string) error {
	expected := strings.TrimSpace(advert.ModelRef)
	if expected == "" {
		return nil
	}

	probeCtx, cancel := context.WithTimeout(ctx, time.Duration(e.cfg.ProbeTimeoutMS)*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet,
		strings.TrimRight(endpoint, "/")+"/v1/models", nil)
	if err != nil {
		return fmt.Errorf("build TTS /v1/models request: %w", err)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("calling TTS /v1/models: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return fmt.Errorf("reading TTS /v1/models: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("TTS /v1/models returned HTTP %d: %s",
			resp.StatusCode, protocol.Truncate(string(raw), 200))
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return fmt.Errorf("TTS /v1/models is not valid JSON: %w", err)
	}
	for _, model := range list.Data {
		if strings.EqualFold(strings.TrimSpace(model.ID), expected) {
			return nil
		}
	}
	return fmt.Errorf("TTS /v1/models does not report %q", expected)
}

// verifyImageModel proves the miner is ready for the catalog checkpoint:
// ComfyUI's /object_info/CheckpointLoaderSimple lists every checkpoint the
// container can load, so the expected model_ref must be one of the choices.
func (e *Engine) verifyImageModel(ctx context.Context, advert protocol.ModelAdvert, endpoint string) error {
	expected := strings.TrimSpace(advert.ModelRef)
	if expected == "" {
		expected = e.cfg.ImageModelID
	}
	if expected == "" {
		return nil
	}

	probeCtx, cancel := context.WithTimeout(ctx, time.Duration(e.cfg.ProbeTimeoutMS)*time.Millisecond)
	defer cancel()
	raw, err := e.getLimited(probeCtx,
		strings.TrimRight(endpoint, "/")+comfyCheckpointNode, maxComfyJSONBytes)
	if err != nil {
		return fmt.Errorf("calling ComfyUI %s: %w", comfyCheckpointNode, err)
	}

	var info map[string]struct {
		Input struct {
			Required map[string]json.RawMessage `json:"required"`
			Optional map[string]json.RawMessage `json:"optional"`
		} `json:"input"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return fmt.Errorf("ComfyUI %s is not valid JSON: %w", comfyCheckpointNode, err)
	}
	node, ok := info["CheckpointLoaderSimple"]
	if !ok {
		return fmt.Errorf("ComfyUI did not describe CheckpointLoaderSimple")
	}
	spec, ok := node.Input.Required["ckpt_name"]
	if !ok {
		spec, ok = node.Input.Optional["ckpt_name"]
	}
	if !ok {
		return fmt.Errorf("ComfyUI CheckpointLoaderSimple has no ckpt_name input")
	}
	names, err := checkpointChoices(spec)
	if err != nil {
		return err
	}
	for _, name := range names {
		if strings.EqualFold(strings.TrimSpace(name), expected) {
			return nil
		}
	}
	return fmt.Errorf("miner has no checkpoint %q (available: %s)",
		expected, protocol.Truncate(strings.Join(names, ", "), 300))
}

// checkpointChoices reads the [[names...], {meta}] shape ComfyUI uses for a
// combo input, tolerating an {"options":[...]} variant.
func checkpointChoices(spec json.RawMessage) ([]string, error) {
	var parts []json.RawMessage
	if err := json.Unmarshal(spec, &parts); err != nil || len(parts) == 0 {
		return nil, fmt.Errorf("ComfyUI ckpt_name has an unexpected shape")
	}
	var names []string
	if err := json.Unmarshal(parts[0], &names); err == nil {
		return names, nil
	}
	var options struct {
		Options []string `json:"options"`
	}
	if err := json.Unmarshal(parts[0], &options); err == nil {
		return options.Options, nil
	}
	return nil, fmt.Errorf("ComfyUI ckpt_name has an unexpected shape")
}

func (e *Engine) expectedModelRef(capability string) string {
	switch capability {
	case protocol.CapEmbedding:
		return e.cfg.TEIModelID
	case protocol.CapRerank:
		return e.cfg.RerankModelID
	default:
		return ""
	}
}

func (e *Engine) has(model string) bool {
	for _, item := range e.capabilities {
		if item == model {
			return true
		}
	}
	return false
}

// Task is one task as the engine executes it. Upload is nil for capabilities
// that answer with a JSON payload and set for artifact capabilities (TTS,
// image), where the generated bytes are PUT to the server's target.
type Task struct {
	Capability string
	Model      string
	Version    string
	Backend    string
	Payload    json.RawMessage
	DeadlineMS uint64
	Upload     *protocol.Upload
}

// Execute runs one legacy task (capability + optional model, no version). It
// is used when a task carries no version; versioned tasks use ExecuteRoute.
func (e *Engine) Execute(capability, model string, payload json.RawMessage, deadlineMS uint64) (any, uint64, string) {
	return e.ExecuteRouteContext(context.Background(), capability, model, "", "", payload, deadlineMS)
}

// ExecuteRoute is ExecuteRouteContext without a parent context.
func (e *Engine) ExecuteRoute(capability, model, version, backend string, payload json.RawMessage, deadlineMS uint64) (any, uint64, string) {
	return e.ExecuteRouteContext(context.Background(), capability, model, version, backend, payload, deadlineMS)
}

// ExecuteRoute runs one task pinned to an exact `slug@version`. The error
// string is returned verbatim to the server as `result.error`, so it is
// user-visible.
//
// parent is the connection's context: when the socket drops, in-flight local
// inference is cancelled instead of burning GPU time for a result nobody can
// receive.
func (e *Engine) ExecuteRouteContext(parent context.Context, capability, model, version, backend string, payload json.RawMessage, deadlineMS uint64) (any, uint64, string) {
	return e.executeTaskContext(parent, Task{
		Capability: capability,
		Model:      model,
		Version:    version,
		Backend:    backend,
		Payload:    payload,
		DeadlineMS: deadlineMS,
	})
}

// ExecuteTaskContext runs one server task verbatim, including the optional
// upload target of an artifact task. It shares the deadline, cancellation and
// concurrency semantics of ExecuteRouteContext.
func (e *Engine) ExecuteTaskContext(parent context.Context, msg protocol.ServerMessage) (any, uint64, string) {
	return e.executeTaskContext(parent, Task{
		Capability: msg.Capability,
		Model:      msg.Model,
		Version:    msg.Version,
		Backend:    msg.Backend,
		Payload:    msg.Payload,
		DeadlineMS: msg.DeadlineMS,
		Upload:     msg.Upload,
	})
}

func (e *Engine) executeTaskContext(parent context.Context, task Task) (any, uint64, string) {
	started := time.Now()

	timeout := time.Duration(e.cfg.InferenceTimeoutSecs) * time.Second
	if task.DeadlineMS > 0 {
		// Leave 1.5s of headroom so the result reaches the server before its
		// own deadline fires; floor at 3s.
		requested := time.Duration(task.DeadlineMS)*time.Millisecond - 1500*time.Millisecond
		if requested < 3*time.Second {
			requested = 3 * time.Second
		}
		timeout = requested
	}

	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	result, err := e.executeInner(ctx, task)
	elapsed := uint64(time.Since(started).Milliseconds())

	if err != nil {
		if parent.Err() != nil {
			return nil, elapsed, "connection closed before the task finished"
		}
		if ctx.Err() == context.DeadlineExceeded {
			return nil, elapsed, fmt.Sprintf(
				"local inference exceeded %.1fs deadline", timeout.Seconds(),
			)
		}
		return nil, elapsed, err.Error()
	}
	return result, elapsed, ""
}

func (e *Engine) executeInner(ctx context.Context, task Task) (any, error) {
	endpoint := ""
	capability := task.Capability
	model := task.Model
	// modelRef is the catalog's backend-side identity (TEI /info id, ComfyUI
	// checkpoint); it is resolved from the matched route.
	modelRef := ""

	if strings.TrimSpace(task.Version) != "" {
		// Exact route: never guess, never substitute another model.
		key := strings.ToLower(strings.TrimSpace(model)) + "@" + strings.TrimSpace(task.Version)
		candidate, ok := e.routes[key]
		if !ok {
			return nil, fmt.Errorf("model `%s` is not installed on this miner", key)
		}
		if capability != "" && capability != candidate.Advert.Capability {
			return nil, fmt.Errorf("model `%s` serves `%s`, not `%s`",
				key, candidate.Advert.Capability, capability)
		}
		if task.Backend != "" && task.Backend != candidate.Advert.Backend {
			return nil, fmt.Errorf("model `%s` runs backend `%s`, not `%s`",
				key, candidate.Advert.Backend, task.Backend)
		}
		capability = candidate.Advert.Capability
		model = candidate.Advert.Slug
		endpoint = candidate.Endpoint
		modelRef = candidate.Advert.ModelRef
	} else {
		expected := canonicalModelForCapability(capability)
		if expected == "" {
			return nil, fmt.Errorf("unknown capability `%s`", capability)
		}
		if strings.TrimSpace(model) == "" {
			model = expected
		}
		if !strings.EqualFold(strings.TrimSpace(model), expected) {
			return nil, fmt.Errorf("model `%s` does not serve capability `%s`", model, capability)
		}
		for _, candidate := range e.routes {
			if candidate.Advert.Capability == capability {
				endpoint = candidate.Endpoint
				modelRef = candidate.Advert.ModelRef
				break
			}
		}
	}

	if !e.capabilityHealthy(capability) {
		return nil, fmt.Errorf("capability `%s` (model `%s`) is not healthy on this miner",
			capability, model)
	}

	switch capability {
	case protocol.CapEmbedding:
		if endpoint == "" {
			endpoint = e.cfg.TEIURL
		}
		return e.embeddingAt(ctx, endpoint, task.Payload)
	case protocol.CapRerank:
		if endpoint == "" {
			endpoint = e.cfg.RerankURL
		}
		return e.rerankAt(ctx, endpoint, task.Payload)
	case protocol.CapTTS:
		if endpoint == "" {
			endpoint = e.cfg.TTSURL
		}
		return e.ttsAt(ctx, endpoint, modelRef, task.Payload, task.Upload)
	case protocol.CapImage:
		if endpoint == "" {
			endpoint = e.cfg.ImageURL
		}
		return e.imageAt(ctx, endpoint, modelRef, task.Payload, task.Upload)
	case protocol.CapChat:
		if endpoint == "" {
			endpoint = e.cfg.LocalAPIBase
		}
		return e.chatAt(ctx, endpoint, modelRef, model, task.Payload)
	default:
		return nil, fmt.Errorf("unknown capability `%s`", capability)
	}
}

// ExecuteChatStream runs a chat task against the miner's local
// OpenAI-compatible server (vLLM / llama.cpp / SGLang / Strata / custom),
// forwarding streamed content deltas before returning the final result.
func (e *Engine) ExecuteChatStream(parent context.Context, msg protocol.ServerMessage, onDelta func(string)) (any, uint64, string) {
	started := time.Now()
	timeout := time.Duration(e.cfg.InferenceTimeoutSecs) * time.Second
	if msg.DeadlineMS > 0 {
		requested := time.Duration(msg.DeadlineMS)*time.Millisecond - 1500*time.Millisecond
		if requested < 3*time.Second {
			requested = 3 * time.Second
		}
		timeout = requested
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	key := strings.ToLower(strings.TrimSpace(msg.Model)) + "@" + strings.TrimSpace(msg.Version)
	candidate, ok := e.routes[key]
	if !ok {
		return nil, uint64(time.Since(started).Milliseconds()), fmt.Sprintf("model `%s` is not installed on this miner", key)
	}
	if msg.Capability != "" && msg.Capability != candidate.Advert.Capability {
		return nil, uint64(time.Since(started).Milliseconds()), fmt.Sprintf(
			"model `%s` serves `%s`, not `%s`", key, candidate.Advert.Capability, msg.Capability)
	}
	if msg.Backend != "" && msg.Backend != candidate.Advert.Backend {
		return nil, uint64(time.Since(started).Milliseconds()), fmt.Sprintf(
			"model `%s` runs backend `%s`, not `%s`", key, candidate.Advert.Backend, msg.Backend)
	}
	endpoint := candidate.Endpoint
	if endpoint == "" {
		endpoint = e.cfg.LocalAPIBase
	}
	result, err := e.chatStream(ctx, endpoint, candidate.Advert.ModelRef, msg.Model, msg.Payload, onDelta)
	elapsed := uint64(time.Since(started).Milliseconds())
	if err != nil {
		if parent.Err() != nil {
			return nil, elapsed, "connection closed before the task finished"
		}
		if ctx.Err() == context.DeadlineExceeded {
			return nil, elapsed, fmt.Sprintf("local inference exceeded %.1fs deadline", timeout.Seconds())
		}
		return nil, elapsed, err.Error()
	}
	return result, elapsed, ""
}

type chatUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage *chatUsage `json:"usage"`
}

func chatUsageMap(usage *chatUsage) map[string]any {
	if usage == nil || (usage.PromptTokens == 0 && usage.CompletionTokens == 0 && usage.TotalTokens == 0) {
		return nil
	}
	total := usage.TotalTokens
	if total == 0 {
		total = usage.PromptTokens + usage.CompletionTokens
	}
	return map[string]any{
		"prompt_tokens":     usage.PromptTokens,
		"completion_tokens": usage.CompletionTokens,
		"total_tokens":      total,
	}
}

func chatResultMap(content string, usage *chatUsage) map[string]any {
	out := map[string]any{
		"role":    "assistant",
		"content": content,
	}
	if m := chatUsageMap(usage); m != nil {
		out["usage"] = m
	}
	return out
}

func buildChatRequestBody(payload json.RawMessage, modelRef, fallbackModel string, stream bool) (map[string]any, error) {
	var body map[string]any
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil, fmt.Errorf("invalid task payload: %w", err)
	}
	if modelRef != "" {
		body["model"] = modelRef
	} else if _, ok := body["model"]; !ok {
		body["model"] = fallbackModel
	}
	body["stream"] = stream
	return body, nil
}

// chatAt is the non-streaming fallback used when a chat task arrives through
// the legacy ExecuteTaskContext path.
func (e *Engine) chatAt(ctx context.Context, endpoint, modelRef, fallbackModel string, payload json.RawMessage) (any, error) {
	body, err := buildChatRequestBody(payload, modelRef, fallbackModel, false)
	if err != nil {
		return nil, err
	}
	rawBody, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(endpoint, "/")+"/v1/chat/completions", bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("content-type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling local chat endpoint: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, fmt.Errorf("reading local chat response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("local chat endpoint returned HTTP %d: %s",
			resp.StatusCode, protocol.Truncate(string(raw), 500))
	}
	var parsed chatResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("local chat response is not valid JSON: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return nil, fmt.Errorf("local chat response had no choices")
	}
	return chatResultMap(parsed.Choices[0].Message.Content, parsed.Usage), nil
}

func (e *Engine) chatStream(ctx context.Context, endpoint, modelRef, fallbackModel string, payload json.RawMessage, onDelta func(string)) (any, error) {
	body, err := buildChatRequestBody(payload, modelRef, fallbackModel, true)
	if err != nil {
		return nil, err
	}
	rawBody, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(endpoint, "/")+"/v1/chat/completions", bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("accept", "text/event-stream")
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling local chat endpoint: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, fmt.Errorf("local chat endpoint returned HTTP %d: %s",
			resp.StatusCode, protocol.Truncate(string(raw), 500))
	}

	// Some compatible servers ignore stream=true and return one JSON body.
	if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		if readErr != nil {
			return nil, fmt.Errorf("reading local chat response: %w", readErr)
		}
		var parsed chatResponse
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("local chat response is not valid JSON: %w", err)
		}
		if len(parsed.Choices) == 0 {
			return nil, fmt.Errorf("local chat response had no choices")
		}
		content := parsed.Choices[0].Message.Content
		if content != "" && onDelta != nil {
			onDelta(content)
		}
		return chatResultMap(content, parsed.Usage), nil
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	var content strings.Builder
	var usage *chatUsage
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		var frame struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *chatUsage `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &frame); err != nil {
			continue
		}
		if len(frame.Choices) > 0 {
			delta := frame.Choices[0].Delta.Content
			if delta != "" {
				content.WriteString(delta)
				if onDelta != nil {
					onDelta(delta)
				}
			}
		}
		if frame.Usage != nil {
			usage = frame.Usage
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading local chat stream: %w", err)
	}
	return chatResultMap(content.String(), usage), nil
}

func canonicalModelForCapability(capability string) string {
	switch capability {
	case protocol.CapEmbedding:
		return protocol.ModelEmbedding
	case protocol.CapRerank:
		return protocol.ModelRerank
	case protocol.CapTTS:
		return protocol.ModelTTS
	case protocol.CapImage:
		return protocol.ModelImage
	default:
		return ""
	}
}

// ---------------------------------------------------------------------------
// Real backends
// ---------------------------------------------------------------------------

func (e *Engine) embeddingAt(ctx context.Context, endpoint string, payload json.RawMessage) (any, error) {
	var body map[string]any
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil, fmt.Errorf("invalid task payload: %w", err)
	}
	inputs, err := embeddingInputs(body)
	if err != nil {
		return nil, err
	}

	reqBody, _ := json.Marshal(map[string]any{"inputs": inputs})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(endpoint, "/")+"/embed", bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("content-type", "application/json")

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling TEI /embed: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading TEI response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("TEI returned HTTP %d: %s", resp.StatusCode, protocol.Truncate(string(raw), 500))
	}

	vectors, err := parseEmbeddingResponse(raw)
	if err != nil {
		return nil, err
	}
	if len(vectors) != len(inputs) {
		return nil, fmt.Errorf("TEI returned %d vector(s) for %d input(s)", len(vectors), len(inputs))
	}

	return map[string]any{
		"embeddings": vectors,
		"usage":      usageForInputs(inputs),
	}, nil
}

func (e *Engine) rerankAt(ctx context.Context, endpoint string, payload json.RawMessage) (any, error) {
	var body struct {
		Query     string   `json:"query"`
		Documents []string `json:"documents"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil, fmt.Errorf("invalid rerank payload: %w", err)
	}
	query := strings.TrimSpace(body.Query)
	if query == "" {
		return nil, fmt.Errorf("rerank payload is missing query")
	}
	if len(body.Documents) == 0 {
		return nil, fmt.Errorf("rerank payload is missing documents")
	}
	if len(body.Documents) > 200 {
		return nil, fmt.Errorf("at most 200 rerank documents are supported")
	}
	for index, doc := range body.Documents {
		if strings.TrimSpace(doc) == "" {
			return nil, fmt.Errorf("rerank document #%d must be a non-empty string", index)
		}
		if len([]rune(doc)) > 8192 {
			return nil, fmt.Errorf("rerank document #%d exceeds 8192 characters", index)
		}
	}

	reqBody, _ := json.Marshal(map[string]any{
		"query":    body.Query,
		"texts":    body.Documents,
		"truncate": true,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(endpoint, "/")+"/rerank", bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("content-type", "application/json")

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling TEI /rerank: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading TEI rerank response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("TEI rerank returned HTTP %d: %s", resp.StatusCode, protocol.Truncate(string(raw), 500))
	}

	results, err := parseRerankResponse(raw, len(body.Documents))
	if err != nil {
		return nil, err
	}
	return map[string]any{"results": results}, nil
}

type teiRerankItem struct {
	Index          int      `json:"index"`
	Score          *float64 `json:"score"`
	RelevanceScore *float64 `json:"relevance_score"`
}

// parseRerankResponse accepts TEI's top-level array or an object wrapper with a
// `results` key, then validates index range, uniqueness and finite scores. The
// server re-validates independently; this only stops obviously broken
// backend output from leaving the machine.
func parseRerankResponse(raw []byte, documentCount int) ([]map[string]any, error) {
	var items []teiRerankItem
	if err := json.Unmarshal(raw, &items); err != nil {
		var wrapper struct {
			Results []teiRerankItem `json:"results"`
		}
		if err := json.Unmarshal(raw, &wrapper); err != nil {
			return nil, fmt.Errorf("TEI rerank response is not a JSON array of results")
		}
		items = wrapper.Results
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("TEI rerank returned no results")
	}
	if len(items) > documentCount {
		return nil, fmt.Errorf("TEI rerank returned %d results for %d documents", len(items), documentCount)
	}

	seen := make(map[int]bool, len(items))
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if item.Index < 0 || item.Index >= documentCount {
			return nil, fmt.Errorf("TEI rerank index %d is out of range", item.Index)
		}
		if seen[item.Index] {
			return nil, fmt.Errorf("TEI rerank returned duplicate index %d", item.Index)
		}
		seen[item.Index] = true

		score := item.Score
		if item.RelevanceScore != nil {
			score = item.RelevanceScore
		}
		if score == nil {
			return nil, fmt.Errorf("TEI rerank result %d has no score", item.Index)
		}
		if isNaN(*score) || isInf(*score) || *score < 0 || *score > 1 {
			return nil, fmt.Errorf("TEI rerank result %d has an invalid score", item.Index)
		}
		out = append(out, map[string]any{"index": item.Index, "relevance_score": *score})
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Artifact backends (TTS audio, generated images)
// ---------------------------------------------------------------------------

// ttsAt synthesises speech through Kokoro-FastAPI
// (`POST /v1/audio/speech`) and uploads the WAV bytes to the task's upload
// target. The server payload is framework-neutral: text, voice.
func (e *Engine) ttsAt(ctx context.Context, endpoint, modelRef string, payload json.RawMessage, upload *protocol.Upload) (any, error) {
	var body struct {
		Text  string `json:"text"`
		Voice string `json:"voice"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil, fmt.Errorf("invalid tts payload: %w", err)
	}
	if strings.TrimSpace(body.Text) == "" {
		return nil, fmt.Errorf("tts payload is missing text")
	}
	if len([]rune(body.Text)) > maxTTSTextRunes {
		return nil, fmt.Errorf("tts text exceeds %d characters", maxTTSTextRunes)
	}
	voice := strings.TrimSpace(body.Voice)
	if len([]rune(voice)) > maxTTSVoiceRunes {
		return nil, fmt.Errorf("tts voice exceeds %d characters", maxTTSVoiceRunes)
	}

	if err := validateUpload(upload); err != nil {
		return nil, err
	}

	request := map[string]any{
		"input":           body.Text,
		"response_format": ttsAudioFormat,
		"speed":           ttsDefaultSpeed,
	}
	// The OpenAI-compatible model id is the catalog model_ref of this route, so
	// one agent can serve several TTS models with distinct endpoints. An empty
	// model_ref leaves the field out and lets the backend use its default.
	if model := strings.TrimSpace(modelRef); model != "" {
		request["model"] = model
	}
	// An empty voice means "server default"; omitting it keeps Kokoro from
	// rejecting the request as an unknown voice.
	if voice != "" {
		request["voice"] = voice
	}
	reqBody, _ := json.Marshal(request)

	audio, err := e.postProduct(ctx, endpoint, ttsSpeechPath, reqBody, artifactMaxBytes(upload), "TTS")
	if err != nil {
		return nil, err
	}
	return e.uploadArtifact(ctx, upload, mimeAudioWAV, audio)
}

// imageAt generates one image through ComfyUI and uploads the PNG. The
// server payload stays framework-neutral: the agent owns the API workflow and
// injects prompt/geometry/steps plus the catalog checkpoint. Out of range
// geometry is clamped instead of failing a paid task.
func (e *Engine) imageAt(ctx context.Context, endpoint, modelRef string, payload json.RawMessage, upload *protocol.Upload) (any, error) {
	var body struct {
		Prompt string `json:"prompt"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
		Steps  int    `json:"steps"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil, fmt.Errorf("invalid image payload: %w", err)
	}
	if strings.TrimSpace(body.Prompt) == "" {
		return nil, fmt.Errorf("image payload is missing prompt")
	}
	if len([]rune(body.Prompt)) > maxImagePromptRune {
		return nil, fmt.Errorf("image prompt exceeds %d characters", maxImagePromptRune)
	}

	if err := validateUpload(upload); err != nil {
		return nil, err
	}

	checkpoint := strings.TrimSpace(modelRef)
	if checkpoint == "" {
		checkpoint = e.cfg.ImageModelID
	}
	if checkpoint == "" {
		checkpoint = "sd_xl_base_1.0.safetensors"
	}

	request := map[string]any{
		"prompt": comfyWorkflow(
			checkpoint,
			body.Prompt,
			clampDimension(body.Width),
			clampDimension(body.Height),
			clampSteps(body.Steps),
		),
		"client_id": e.comfyClientID(),
	}
	reqBody, _ := json.Marshal(request)

	raw, err := e.postProduct(ctx, endpoint, comfyPromptPath, reqBody, 256<<10, "ComfyUI")
	if err != nil {
		return nil, err
	}
	var submitted struct {
		PromptID   string                     `json:"prompt_id"`
		NodeErrors map[string]json.RawMessage `json:"node_errors"`
	}
	if err := json.Unmarshal(raw, &submitted); err != nil {
		return nil, fmt.Errorf("ComfyUI /prompt is not valid JSON: %w", err)
	}
	if len(submitted.NodeErrors) > 0 {
		return nil, fmt.Errorf("ComfyUI rejected the workflow: %s",
			protocol.Truncate(string(raw), 500))
	}
	if submitted.PromptID == "" {
		return nil, fmt.Errorf("ComfyUI /prompt returned no prompt_id: %s",
			protocol.Truncate(string(raw), 300))
	}

	image, err := e.waitForImage(ctx, endpoint, submitted.PromptID)
	if err != nil {
		return nil, err
	}
	product, err := e.downloadComfyImage(ctx, endpoint, image, artifactMaxBytes(upload))
	if err != nil {
		return nil, err
	}
	return e.uploadArtifact(ctx, upload, mimeImagePNG, product)
}

// comfyImage is one entry of a SaveImage output.
type comfyImage struct {
	Filename  string `json:"filename"`
	Subfolder string `json:"subfolder"`
	Type      string `json:"type"`
}

// comfyWorkflow is the fixed txt2img API graph. Only the checkpoint, prompt,
// geometry and steps vary; swapping SDXL for a Flux-class checkpoint is a
// catalog change, not an agent change.
func comfyWorkflow(checkpoint, prompt string, width, height, steps int) map[string]any {
	return map[string]any{
		"1": map[string]any{
			"class_type": "CheckpointLoaderSimple",
			"inputs":     map[string]any{"ckpt_name": checkpoint},
		},
		"2": map[string]any{
			"class_type": "CLIPTextEncode",
			"inputs":     map[string]any{"text": prompt, "clip": []any{"1", 1}},
		},
		"3": map[string]any{
			"class_type": "CLIPTextEncode",
			"inputs":     map[string]any{"text": "", "clip": []any{"1", 1}},
		},
		"4": map[string]any{
			"class_type": "EmptyLatentImage",
			"inputs":     map[string]any{"width": width, "height": height, "batch_size": 1},
		},
		"5": map[string]any{
			"class_type": "KSampler",
			"inputs": map[string]any{
				"seed":         rand.Int63n(1 << 50),
				"steps":        steps,
				"cfg":          7.0,
				"sampler_name": "euler",
				"scheduler":    "normal",
				"denoise":      1.0,
				"model":        []any{"1", 0},
				"positive":     []any{"2", 0},
				"negative":     []any{"3", 0},
				"latent_image": []any{"4", 0},
			},
		},
		"6": map[string]any{
			"class_type": "VAEDecode",
			"inputs":     map[string]any{"samples": []any{"5", 0}, "vae": []any{"1", 2}},
		},
		"7": map[string]any{
			"class_type": "SaveImage",
			"inputs":     map[string]any{"filename_prefix": "nexus", "images": []any{"6", 0}},
		},
	}
}

func (e *Engine) comfyClientID() string {
	if id := strings.TrimSpace(e.cfg.NodeID); id != "" {
		return id
	}
	return "nexus-grid-miner"
}

// waitForImage polls /history until the prompt has an image, fails when ComfyUI
// reports an error or drops the prompt from the queue, and interrupts the
// backend when the task context goes away.
func (e *Engine) waitForImage(ctx context.Context, endpoint, promptID string) (comfyImage, error) {
	// A cancelled or timed-out task must not leave ComfyUI burning GPU time.
	defer func() {
		if ctx.Err() != nil {
			e.interruptComfy(endpoint, promptID)
		}
	}()

	ticker := time.NewTicker(imagePollInterval)
	defer ticker.Stop()

	seenQueued := false
	for {
		image, found, err := e.comfyHistory(ctx, endpoint, promptID)
		if err != nil {
			return comfyImage{}, err
		}
		if found {
			return image, nil
		}

		queued, err := e.comfyQueued(ctx, endpoint, promptID)
		if err != nil {
			return comfyImage{}, err
		}
		switch {
		case queued:
			seenQueued = true
		case seenQueued:
			return comfyImage{}, fmt.Errorf("ComfyUI dropped prompt %s without an image", promptID)
		}

		select {
		case <-ctx.Done():
			return comfyImage{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

// comfyHistory returns the finished image for promptID. found is false while
// the prompt is still running.
func (e *Engine) comfyHistory(ctx context.Context, endpoint, promptID string) (comfyImage, bool, error) {
	raw, err := e.getLimited(ctx,
		strings.TrimRight(endpoint, "/")+comfyHistoryPath+url.PathEscape(promptID),
		maxComfyJSONBytes)
	if err != nil {
		return comfyImage{}, false, fmt.Errorf("calling ComfyUI history: %w", err)
	}

	var envelope map[string]struct {
		Status struct {
			StatusStr string          `json:"status_str"`
			Completed bool            `json:"completed"`
			Messages  json.RawMessage `json:"messages"`
		} `json:"status"`
		Outputs map[string]struct {
			Images []comfyImage `json:"images"`
		} `json:"outputs"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return comfyImage{}, false, fmt.Errorf("ComfyUI history is not valid JSON: %w", err)
	}
	entry, ok := envelope[promptID]
	if !ok {
		return comfyImage{}, false, nil
	}
	if entry.Status.StatusStr == "error" {
		return comfyImage{}, false, fmt.Errorf("ComfyUI prompt failed: %s",
			protocol.Truncate(string(entry.Status.Messages), 500))
	}
	for _, output := range entry.Outputs {
		for _, image := range output.Images {
			if strings.TrimSpace(image.Filename) == "" {
				continue
			}
			if image.Type == "" {
				image.Type = "output"
			}
			return image, true, nil
		}
	}
	if entry.Status.Completed {
		return comfyImage{}, false, fmt.Errorf("ComfyUI prompt finished without an image")
	}
	return comfyImage{}, false, nil
}

// comfyQueued reports whether the prompt is still running or pending. A prompt
// that was queued and then vanished without history means the queue was
// cleared (server restart or manual delete).
func (e *Engine) comfyQueued(ctx context.Context, endpoint, promptID string) (bool, error) {
	raw, err := e.getLimited(ctx, strings.TrimRight(endpoint, "/")+comfyQueuePath, maxComfyJSONBytes)
	if err != nil {
		return false, fmt.Errorf("calling ComfyUI /queue: %w", err)
	}
	var queue struct {
		Running [][]any `json:"queue_running"`
		Pending [][]any `json:"queue_pending"`
	}
	if err := json.Unmarshal(raw, &queue); err != nil {
		return false, fmt.Errorf("ComfyUI /queue is not valid JSON: %w", err)
	}
	for _, item := range append(queue.Running, queue.Pending...) {
		// Each entry is [number, prompt_id, prompt, extra_data, outputs].
		if len(item) > 1 {
			if id, ok := item[1].(string); ok && id == promptID {
				return true, nil
			}
		}
	}
	return false, nil
}

// downloadComfyImage fetches the PNG bytes through /view and applies the task's
// artifact cap.
func (e *Engine) downloadComfyImage(ctx context.Context, endpoint string, image comfyImage, limit int64) ([]byte, error) {
	query := url.Values{}
	query.Set("filename", image.Filename)
	query.Set("subfolder", image.Subfolder)
	query.Set("type", image.Type)

	raw, err := e.getLimited(ctx,
		strings.TrimRight(endpoint, "/")+comfyViewPath+"?"+query.Encode(), limit)
	if err != nil {
		return nil, fmt.Errorf("downloading ComfyUI image: %w", err)
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("ComfyUI returned an empty image")
	}
	return raw, nil
}

// interruptComfy cancels the running prompt. It runs detached from the task
// context, which is already cancelled at that point.
func (e *Engine) interruptComfy(endpoint, promptID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	body, _ := json.Marshal(map[string]string{"prompt_id": promptID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(endpoint, "/")+comfyInterruptPath, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("content-type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		slog.Debug("ComfyUI interrupt failed", "endpoint", endpoint, "err", err)
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8*1024))
}

// getLimited performs a GET and reads at most limit bytes.
func (e *Engine) getLimited(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, protocol.Truncate(string(raw), 200))
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("response exceeds the %d byte limit", limit)
	}
	return raw, nil
}

// postProduct calls a generating backend and reads at most limit bytes. A
// backend that streams more than the task allows is reported as a failure
// rather than uploaded.
func (e *Engine) postProduct(ctx context.Context, endpoint, path string, body []byte, limit int64, what string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(endpoint, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("content-type", "application/json")

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling %s backend %s: %w", what, path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("reading %s response: %w", what, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s backend returned HTTP %d: %s",
			what, resp.StatusCode, protocol.Truncate(string(raw), 500))
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("%s product exceeds the %d byte limit", what, limit)
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("%s backend returned no bytes", what)
	}
	return raw, nil
}

// uploadArtifact PUTs the product to the server's target and returns the
// metadata the result frame carries.
func (e *Engine) uploadArtifact(ctx context.Context, upload *protocol.Upload, mime string, raw []byte) (any, error) {
	sum := sha256.Sum256(raw)
	artifact := protocol.Artifact{
		Mime:   mime,
		Bytes:  int64(len(raw)),
		SHA256: hex.EncodeToString(sum[:]),
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, upload.URL, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("build artifact upload request: %w", err)
	}
	req.Header.Set("Content-Type", mime)
	for key, value := range upload.Headers {
		req.Header.Set(key, value)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("uploading artifact: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("artifact upload returned HTTP %d", resp.StatusCode)
	}
	return artifact, nil
}

func artifactMaxBytes(upload *protocol.Upload) int64 {
	if upload != nil && upload.MaxBytes > 0 {
		return upload.MaxBytes
	}
	return DefaultArtifactMaxBytes
}

// validateUpload rejects a task that cannot be delivered before paying for
// inference.
func validateUpload(upload *protocol.Upload) error {
	if upload == nil || strings.TrimSpace(upload.URL) == "" {
		return fmt.Errorf("artifact task is missing an upload target")
	}
	parsed, err := url.Parse(upload.URL)
	if err != nil || parsed.Host == "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("artifact task upload url %q is not an http(s) URL", upload.URL)
	}
	return nil
}

func clampDimension(v int) int {
	switch {
	case v <= 0:
		return defaultImageDimension
	case v < minImageDimension:
		return minImageDimension
	case v > maxImageDimension:
		return maxImageDimension
	default:
		return v
	}
}

func clampSteps(v int) int {
	switch {
	case v <= 0:
		return defaultImageSteps
	case v < minImageSteps:
		return minImageSteps
	case v > maxImageSteps:
		return maxImageSteps
	default:
		return v
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func (e *Engine) probe(ctx context.Context, enabled bool, url string) bool {
	if !enabled {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, time.Duration(e.cfg.ProbeTimeoutMS)*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, url, nil)
	if err != nil {
		slog.Warn("health probe request build failed", "url", url, "err", err)
		return false
	}
	resp, err := e.client.Do(req)
	if err != nil {
		slog.Warn("health probe failed", "url", url, "err", err)
		return false
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		slog.Warn("health probe returned non-2xx", "url", url, "status", resp.StatusCode)
		return false
	}
	return true
}

func embeddingInputs(body map[string]any) ([]string, error) {
	raw, ok := body["input"]
	if !ok {
		return nil, fmt.Errorf("embedding payload is missing input")
	}

	switch v := raw.(type) {
	case string:
		return []string{v}, nil
	case []any:
		inputs := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("embedding input must be strings, not token arrays")
			}
			inputs = append(inputs, s)
		}
		if len(inputs) == 0 {
			return nil, fmt.Errorf("embedding input must not be empty")
		}
		if len(inputs) > 64 {
			return nil, fmt.Errorf("at most 64 embedding inputs are supported")
		}
		return inputs, nil
	default:
		return nil, fmt.Errorf("embedding input must be a string or an array of strings")
	}
}

// parseEmbeddingResponse accepts TEI's `[[...]]`, a single `[...]`, or any
// object with an `embeddings` key.
func parseEmbeddingResponse(raw []byte) ([][]float64, error) {
	var direct [][]float64
	if err := json.Unmarshal(raw, &direct); err == nil {
		if err := validateVectors(direct); err != nil {
			return nil, err
		}
		return direct, nil
	}

	var single []float64
	if err := json.Unmarshal(raw, &single); err == nil {
		vectors := [][]float64{single}
		if err := validateVectors(vectors); err != nil {
			return nil, err
		}
		return vectors, nil
	}

	var wrapper struct {
		Embeddings [][]float64 `json:"embeddings"`
	}
	if err := json.Unmarshal(raw, &wrapper); err == nil && wrapper.Embeddings != nil {
		if err := validateVectors(wrapper.Embeddings); err != nil {
			return nil, err
		}
		return wrapper.Embeddings, nil
	}

	return nil, fmt.Errorf("TEI response is missing a numeric embedding array")
}

func validateVectors(vectors [][]float64) error {
	if len(vectors) == 0 {
		return fmt.Errorf("TEI returned zero vectors")
	}
	for _, vector := range vectors {
		if len(vector) == 0 || len(vector) > 8192 {
			return fmt.Errorf("TEI vector has invalid dimensions")
		}
		for _, v := range vector {
			if isNaN(v) || isInf(v) {
				return fmt.Errorf("TEI vector contains a non-finite value")
			}
		}
	}
	return nil
}

func isNaN(v float64) bool { return v != v }
func isInf(v float64) bool {
	return v > 1.7976931348623157e308 || v < -1.7976931348623157e308
}

// usageForInputs estimates token usage (about four characters per token). The
// server bills embeddings by its own count; this is informational.
func usageForInputs(inputs []string) map[string]int64 {
	var tokens int64
	for _, input := range inputs {
		n := int64(len([]rune(input)) / 4)
		if n < 1 {
			n = 1
		}
		tokens += n
	}
	return map[string]int64{"prompt_tokens": tokens, "total_tokens": tokens}
}
