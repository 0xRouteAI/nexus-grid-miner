// Package manifest parses and verifies platform-signed model release
// documents (nexus-grid.model-release.v1 / ADR-0010 / P2-01 / N2-03).
//
// Miners trust only an explicitly supplied platform Ed25519 public key,
// verify weight digests against a local cache, and select TEI image digests
// by GPU compute capability. Weights are never redistributed.
package manifest

import "fmt"

const (
	// SchemaModelReleaseV1 is the only release schema this package accepts.
	SchemaModelReleaseV1 = "nexus-grid.model-release.v1"

	// ManifestVersionV1 is the only supported manifest_version.
	ManifestVersionV1 = 1

	SlugEmbedding = "bge-m3"
	SlugRerank    = "bge-reranker-v2-m3"

	CapEmbedding = "embedding"
	CapRerank    = "rerank"

	BackendEmbed  = "tei-embed"
	BackendRerank = "tei-rerank"

	StatusTest       = "test"
	StatusProduction = "production"

	BenchmarkPending  = "pending"
	BenchmarkRecorded = "recorded"

	SigAlgEd25519 = "ed25519"
	SigPayload    = "release.json"

	ImageRepository = "ghcr.io/huggingface/text-embeddings-inference"
)

// Release is a parsed nexus-grid.model-release.v1 document.
type Release struct {
	Schema          string            `json:"schema"`
	ManifestVersion int               `json:"manifest_version"`
	Status          string            `json:"status"`
	PublishedAt     string            `json:"published_at"`
	Issuer          string            `json:"issuer,omitempty"`
	Models          []ModelEntry      `json:"models"`
	Distribution    Distribution      `json:"distribution"`
	Signature       SignatureEvidence `json:"signature"`
}

// ModelEntry describes one launch model and its runtime/weights pins.
type ModelEntry struct {
	Slug        string    `json:"slug"`
	Capability  string    `json:"capability"`
	Version     string    `json:"version"`
	DisplayName string    `json:"display_name,omitempty"`
	License     string    `json:"license"`
	LicenseURL  string    `json:"license_url,omitempty"`
	Attribution string    `json:"attribution,omitempty"`
	Weights     Weights   `json:"weights"`
	Runtime     Runtime   `json:"runtime"`
	Hardware    Hardware  `json:"hardware"`
	Benchmark   Benchmark `json:"benchmark"`
}

// Weights lists local-cache files that must match published SHA-256 digests.
type Weights struct {
	Source   string       `json:"source"`
	Repo     string       `json:"repo"`
	Revision string       `json:"revision"`
	Files    []WeightFile `json:"files"`
	Note     string       `json:"note,omitempty"`
}

// WeightFile is one path under a local model root.
type WeightFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes,omitempty"`
}

// Runtime pins the TEI backend and per-arch image digests.
type Runtime struct {
	Backend         string        `json:"backend"`
	ImageRepository string        `json:"image_repository"`
	ImageByArch     []ImageByArch `json:"image_by_arch"`
	Startup         Startup       `json:"startup"`
}

// ImageByArch selects a TEI tag/digest for a closed compute-capability range.
type ImageByArch struct {
	ComputeCapabilityMin string `json:"compute_capability_min"`
	ComputeCapabilityMax string `json:"compute_capability_max"`
	Tag                  string `json:"tag"`
	Digest               string `json:"digest"`
}

// Startup is the TEI process env/args from the release.
type Startup struct {
	Env  map[string]string `json:"env"`
	Args []string          `json:"args"`
}

// Hardware carries VRAM admission hints from the release.
type Hardware struct {
	MinVRAMMB         int  `json:"min_vram_mb"`
	RecommendedVRAMMB int  `json:"recommended_vram_mb"`
	OneModelPerGPU    bool `json:"one_model_per_gpu"`
}

// Benchmark is optional quality evidence; production requires recorded.
type Benchmark struct {
	Status      string            `json:"status"`
	SuiteID     string            `json:"suite_id,omitempty"`
	EvidenceURI string            `json:"evidence_uri,omitempty"`
	Metrics     *BenchmarkMetrics `json:"metrics,omitempty"`
}

// BenchmarkMetrics holds recorded latency/deviation numbers.
type BenchmarkMetrics struct {
	P50LatencyMS   float64 `json:"p50_latency_ms,omitempty"`
	P95LatencyMS   float64 `json:"p95_latency_ms,omitempty"`
	MaxOutputDelta float64 `json:"max_output_delta,omitempty"`
}

// Distribution describes where the signed release is published.
type Distribution struct {
	ObjectStore string              `json:"object_store"`
	Endpoint    string              `json:"endpoint,omitempty"`
	Bucket      string              `json:"bucket,omitempty"`
	KeyPrefix   string              `json:"key_prefix"`
	Objects     DistributionObjects `json:"objects"`
}

// DistributionObjects names the release/signature objects under key_prefix.
type DistributionObjects struct {
	Release   string `json:"release"`
	Signature string `json:"signature"`
	PublicKey string `json:"public_key,omitempty"`
}

// SignatureEvidence is detached Ed25519 evidence over unsigned release.json.
// Encoding shape is validated here; cryptographic trust requires an
// explicitly supplied platform public key (never invented).
type SignatureEvidence struct {
	Alg           string `json:"alg"`
	KeyID         string `json:"key_id"`
	Payload       string `json:"payload"`
	PayloadSHA256 string `json:"payload_sha256"`
	SignatureB64  string `json:"signature_b64"`
	SignedAt      string `json:"signed_at,omitempty"`
	PublicKeyB64  string `json:"public_key_b64,omitempty"`
}

// Model returns the entry for slug, or an error if missing.
func (r Release) Model(slug string) (ModelEntry, error) {
	for _, m := range r.Models {
		if m.Slug == slug {
			return m, nil
		}
	}
	return ModelEntry{}, fmt.Errorf("manifest: model %q not found", slug)
}
