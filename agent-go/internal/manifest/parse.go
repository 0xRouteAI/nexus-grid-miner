package manifest

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var (
	sha256HexRE     = regexp.MustCompile(`^[a-f0-9]{64}$`)
	dockerDigestRE  = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	computeCapRE    = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)
	ed25519SigB64RE = regexp.MustCompile(`^[A-Za-z0-9+/]{86}==$`)
	ed25519PubB64RE = regexp.MustCompile(`^[A-Za-z0-9+/]{43}=$`)
)

// ParseRelease decodes and structurally validates a model-release document.
// Cryptographic authenticity is not checked here; use VerifySignature with an
// explicitly supplied platform public key.
func ParseRelease(raw []byte) (Release, error) {
	if len(raw) == 0 {
		return Release{}, fmt.Errorf("manifest: empty document")
	}
	var release Release
	if err := json.Unmarshal(raw, &release); err != nil {
		return Release{}, fmt.Errorf("manifest: decode: %w", err)
	}
	if err := validateRelease(release); err != nil {
		return Release{}, err
	}
	return release, nil
}

func validateRelease(r Release) error {
	if r.Schema != SchemaModelReleaseV1 {
		return fmt.Errorf("manifest: unsupported schema %q", r.Schema)
	}
	if r.ManifestVersion != ManifestVersionV1 {
		return fmt.Errorf("manifest: unsupported manifest_version %d", r.ManifestVersion)
	}
	switch r.Status {
	case StatusTest, StatusProduction:
	default:
		return fmt.Errorf("manifest: invalid status %q", r.Status)
	}
	if strings.TrimSpace(r.PublishedAt) == "" {
		return fmt.Errorf("manifest: published_at is required")
	}
	if err := validateModels(r.Models, r.Status); err != nil {
		return err
	}
	if err := validateDistribution(r.Distribution); err != nil {
		return err
	}
	if err := validateSignatureShape(r.Signature); err != nil {
		return err
	}
	return nil
}

func validateModels(models []ModelEntry, status string) error {
	if len(models) != 2 {
		return fmt.Errorf("manifest: want exactly 2 models, got %d", len(models))
	}
	seen := make(map[string]bool, 2)
	for i, m := range models {
		if err := validateModel(m, i); err != nil {
			return err
		}
		if seen[m.Slug] {
			return fmt.Errorf("manifest: duplicate model slug %q", m.Slug)
		}
		seen[m.Slug] = true
		if status == StatusProduction && m.Benchmark.Status != BenchmarkRecorded {
			return fmt.Errorf("manifest: status=production requires benchmark.status=recorded for %q (got %q)",
				m.Slug, m.Benchmark.Status)
		}
	}
	if !seen[SlugEmbedding] || !seen[SlugRerank] {
		return fmt.Errorf("manifest: models must be %q and %q", SlugEmbedding, SlugRerank)
	}
	return nil
}

func validateModel(m ModelEntry, idx int) error {
	prefix := fmt.Sprintf("manifest: models[%d]", idx)
	switch m.Slug {
	case SlugEmbedding, SlugRerank:
	default:
		return fmt.Errorf("%s: unsupported slug %q", prefix, m.Slug)
	}
	if m.Version != "1.0.0" {
		return fmt.Errorf("%s: version must be 1.0.0, got %q", prefix, m.Version)
	}
	if strings.TrimSpace(m.License) == "" {
		return fmt.Errorf("%s: license is required", prefix)
	}

	wantCap, wantBackend := expectedCapabilityBackend(m.Slug)
	if m.Capability != wantCap {
		return fmt.Errorf("%s: slug %q requires capability %q, got %q", prefix, m.Slug, wantCap, m.Capability)
	}
	if m.Runtime.Backend != wantBackend {
		return fmt.Errorf("%s: slug %q / capability %q requires backend %q, got %q",
			prefix, m.Slug, m.Capability, wantBackend, m.Runtime.Backend)
	}
	if m.Runtime.ImageRepository != ImageRepository {
		return fmt.Errorf("%s: image_repository must be %q", prefix, ImageRepository)
	}
	if err := validateImageByArch(m.Runtime.ImageByArch, prefix); err != nil {
		return err
	}
	if err := validateWeights(m.Weights, prefix); err != nil {
		return err
	}
	if m.Hardware.MinVRAMMB < 1 || m.Hardware.MinVRAMMB > 7680 {
		return fmt.Errorf("%s: min_vram_mb out of range", prefix)
	}
	if m.Hardware.RecommendedVRAMMB < 1 {
		return fmt.Errorf("%s: recommended_vram_mb must be >= 1", prefix)
	}
	if !m.Hardware.OneModelPerGPU {
		return fmt.Errorf("%s: one_model_per_gpu must be true", prefix)
	}
	switch m.Benchmark.Status {
	case BenchmarkPending, BenchmarkRecorded:
	default:
		return fmt.Errorf("%s: invalid benchmark.status %q", prefix, m.Benchmark.Status)
	}
	if m.Benchmark.Status == BenchmarkRecorded {
		if strings.TrimSpace(m.Benchmark.SuiteID) == "" {
			return fmt.Errorf("%s: recorded benchmark requires suite_id", prefix)
		}
		if m.Benchmark.Metrics == nil {
			return fmt.Errorf("%s: recorded benchmark requires metrics", prefix)
		}
	}
	return nil
}

func expectedCapabilityBackend(slug string) (capability, backend string) {
	switch slug {
	case SlugEmbedding:
		return CapEmbedding, BackendEmbed
	case SlugRerank:
		return CapRerank, BackendRerank
	default:
		return "", ""
	}
}

func validateWeights(w Weights, prefix string) error {
	if w.Source != "huggingface" {
		return fmt.Errorf("%s: weights.source must be huggingface", prefix)
	}
	if strings.TrimSpace(w.Repo) == "" {
		return fmt.Errorf("%s: weights.repo is required", prefix)
	}
	if len(w.Revision) < 7 {
		return fmt.Errorf("%s: weights.revision is too short", prefix)
	}
	if len(w.Files) < 1 {
		return fmt.Errorf("%s: weights.files must be non-empty", prefix)
	}
	for i, f := range w.Files {
		if strings.TrimSpace(f.Path) == "" {
			return fmt.Errorf("%s: weights.files[%d].path is required", prefix, i)
		}
		if strings.Contains(f.Path, "..") || strings.HasPrefix(f.Path, "/") || strings.Contains(f.Path, `\`) {
			return fmt.Errorf("%s: weights.files[%d].path %q is unsafe", prefix, i, f.Path)
		}
		if !sha256HexRE.MatchString(f.SHA256) {
			return fmt.Errorf("%s: weights.files[%d].sha256 must be lowercase hex (64 chars)", prefix, i)
		}
	}
	return nil
}

func validateImageByArch(images []ImageByArch, prefix string) error {
	if len(images) < 1 {
		return fmt.Errorf("%s: image_by_arch must be non-empty", prefix)
	}
	spans := make([]archSpan, 0, len(images))
	for i, img := range images {
		if !computeCapRE.MatchString(img.ComputeCapabilityMin) || !computeCapRE.MatchString(img.ComputeCapabilityMax) {
			return fmt.Errorf("%s: image_by_arch[%d]: compute capability must look like X.Y", prefix, i)
		}
		if strings.TrimSpace(img.Tag) == "" {
			return fmt.Errorf("%s: image_by_arch[%d]: tag is required", prefix, i)
		}
		if !dockerDigestRE.MatchString(img.Digest) {
			return fmt.Errorf("%s: image_by_arch[%d]: digest must be sha256:<64 lowercase hex>", prefix, i)
		}
		min, err := parseComputeCapability(img.ComputeCapabilityMin)
		if err != nil {
			return fmt.Errorf("%s: image_by_arch[%d].min: %w", prefix, i, err)
		}
		max, err := parseComputeCapability(img.ComputeCapabilityMax)
		if err != nil {
			return fmt.Errorf("%s: image_by_arch[%d].max: %w", prefix, i, err)
		}
		if max.less(min) {
			return fmt.Errorf("%s: image_by_arch[%d]: max %s < min %s", prefix, i, img.ComputeCapabilityMax, img.ComputeCapabilityMin)
		}
		spans = append(spans, archSpan{min: min, max: max, tag: img.Tag})
	}
	if err := ensureDisjoint(spans); err != nil {
		return fmt.Errorf("%s: %w", prefix, err)
	}
	return nil
}

func validateDistribution(d Distribution) error {
	switch d.ObjectStore {
	case "s3", "r2":
	default:
		return fmt.Errorf("manifest: distribution.object_store must be s3 or r2")
	}
	if strings.TrimSpace(d.KeyPrefix) == "" {
		return fmt.Errorf("manifest: distribution.key_prefix is required")
	}
	if d.Objects.Release != "release.json" {
		return fmt.Errorf("manifest: distribution.objects.release must be release.json")
	}
	if d.Objects.Signature != "release.json.sig" {
		return fmt.Errorf("manifest: distribution.objects.signature must be release.json.sig")
	}
	return nil
}

func validateSignatureShape(sig SignatureEvidence) error {
	if sig.Alg != SigAlgEd25519 {
		return fmt.Errorf("manifest: signature.alg must be ed25519")
	}
	if strings.TrimSpace(sig.KeyID) == "" {
		return fmt.Errorf("manifest: signature.key_id is required")
	}
	if sig.Payload != SigPayload {
		return fmt.Errorf("manifest: signature.payload must be release.json")
	}
	if !sha256HexRE.MatchString(sig.PayloadSHA256) {
		return fmt.Errorf("manifest: signature.payload_sha256 must be lowercase hex (64 chars)")
	}
	if !ed25519SigB64RE.MatchString(sig.SignatureB64) {
		return fmt.Errorf("manifest: signature.signature_b64 encoding is invalid")
	}
	if sig.PublicKeyB64 != "" && !ed25519PubB64RE.MatchString(sig.PublicKeyB64) {
		return fmt.Errorf("manifest: signature.public_key_b64 encoding is invalid")
	}
	return nil
}
