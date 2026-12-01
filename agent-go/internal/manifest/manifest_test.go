package manifest

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readTestdata(t *testing.T, rel string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", rel))
	if err != nil {
		t.Fatalf("read testdata/%s: %v", rel, err)
	}
	return raw
}

func TestParseReleasePositiveFixture(t *testing.T) {
	release, err := ParseRelease(readTestdata(t, "positive/test-release.json"))
	if err != nil {
		t.Fatalf("ParseRelease: %v", err)
	}
	if release.Schema != SchemaModelReleaseV1 || release.Status != StatusTest {
		t.Fatalf("schema/status = %q/%q", release.Schema, release.Status)
	}
	if len(release.Models) != 2 {
		t.Fatalf("models = %d", len(release.Models))
	}
	embed, err := release.Model(SlugEmbedding)
	if err != nil {
		t.Fatal(err)
	}
	if embed.Runtime.Backend != BackendEmbed || embed.Capability != CapEmbedding {
		t.Fatalf("embedding entry = %+v", embed)
	}
	rerank, err := release.Model(SlugRerank)
	if err != nil {
		t.Fatal(err)
	}
	if rerank.Runtime.Backend != BackendRerank {
		t.Fatalf("rerank backend = %q", rerank.Runtime.Backend)
	}
}

func TestParseReleaseNegativeFixtures(t *testing.T) {
	cases := []struct {
		name string
		path string
		want string
	}{
		{"backend mismatch", "negative/backend-mismatch.json", "requires backend"},
		{"bad digest", "negative/bad-digest.json", "sha256"},
		{"duplicate slug", "negative/duplicate-slug.json", "duplicate"},
		{"missing models", "negative/missing-models.json", "exactly 2"},
		{"production pending", "negative/production-pending-benchmark.json", "benchmark.status=recorded"},
		{"short signature", "negative/short-signature.json", "signature_b64"},
		{"overlapping arch", "semantic-negative/overlapping-arch-ranges.json", "overlapping"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRelease(readTestdata(t, tc.path))
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q, want substring %q", err, tc.want)
			}
		})
	}
}

func TestSelectRuntime(t *testing.T) {
	release, err := ParseRelease(readTestdata(t, "positive/test-release.json"))
	if err != nil {
		t.Fatal(err)
	}
	model, err := release.Model(SlugEmbedding)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		cc      string
		wantTag string
		wantDig string
		ok      bool
	}{
		{"turing", "7.5", "turing-1.10", "sha256:1111111111111111111111111111111111111111111111111111111111111111", true},
		{"ampere-80", "8.0", "1.10", "sha256:4444444444444444444444444444444444444444444444444444444444444444", true},
		{"ampere-86", "8.6", "86-1.10", "sha256:2222222222222222222222222222222222222222222222222222222222222222", true},
		{"ada", "8.9", "89-1.10", "sha256:3333333333333333333333333333333333333333333333333333333333333333", true},
		{"too old", "7.0", "", "", false},
		{"gap", "8.1", "", "", false},
		{"bad cc", "8", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tag, digest, err := SelectRuntime(model, tc.cc)
			if tc.ok {
				if err != nil {
					t.Fatalf("SelectRuntime: %v", err)
				}
				if tag != tc.wantTag || digest != tc.wantDig {
					t.Fatalf("got %s@%s, want %s@%s", tag, digest, tc.wantTag, tc.wantDig)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error, got %s@%s", tag, digest)
			}
		})
	}
}

func TestSelectRuntimeOverlappingRanges(t *testing.T) {
	// Bypass ParseRelease (which also rejects overlaps) to assert SelectRuntime.
	model := ModelEntry{
		Slug: SlugEmbedding,
		Runtime: Runtime{
			ImageByArch: []ImageByArch{
				{ComputeCapabilityMin: "8.0", ComputeCapabilityMax: "8.9", Tag: "wide", Digest: "sha256:" + strings.Repeat("1", 64)},
				{ComputeCapabilityMin: "8.6", ComputeCapabilityMax: "8.6", Tag: "86", Digest: "sha256:" + strings.Repeat("2", 64)},
			},
		},
	}
	if _, _, err := SelectRuntime(model, "8.6"); err == nil || !strings.Contains(err.Error(), "overlapping") {
		t.Fatalf("expected overlapping error, got %v", err)
	}
}

func TestVerifyWeights(t *testing.T) {
	contentOK := []byte("weight-bytes")
	sum := sha256.Sum256(contentOK)
	goodHex := hex.EncodeToString(sum[:])

	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "onnx", "model.onnx"), contentOK)

	model := ModelEntry{
		Slug: SlugEmbedding,
		Weights: Weights{
			Files: []WeightFile{{Path: "onnx/model.onnx", SHA256: goodHex}},
		},
	}
	if err := VerifyWeights(model, root); err != nil {
		t.Fatalf("VerifyWeights: %v", err)
	}

	cases := []struct {
		name  string
		setup func(t *testing.T) (ModelEntry, string)
		want  string
	}{
		{
			name: "missing file",
			setup: func(t *testing.T) (ModelEntry, string) {
				dir := t.TempDir()
				return ModelEntry{
					Slug:    SlugEmbedding,
					Weights: Weights{Files: []WeightFile{{Path: "missing.bin", SHA256: goodHex}}},
				}, dir
			},
			want: "open",
		},
		{
			name: "tampered content",
			setup: func(t *testing.T) (ModelEntry, string) {
				dir := t.TempDir()
				mustWrite(t, filepath.Join(dir, "onnx", "model.onnx"), []byte("tampered"))
				return ModelEntry{
					Slug:    SlugEmbedding,
					Weights: Weights{Files: []WeightFile{{Path: "onnx/model.onnx", SHA256: goodHex}}},
				}, dir
			},
			want: "digest mismatch",
		},
		{
			name: "path escape",
			setup: func(t *testing.T) (ModelEntry, string) {
				return ModelEntry{
					Slug:    SlugEmbedding,
					Weights: Weights{Files: []WeightFile{{Path: "../outside", SHA256: goodHex}}},
				}, root
			},
			want: "unsafe",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, dir := tc.setup(t)
			err := VerifyWeights(m, dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestVerifySignatureAndCacheRoundTrip(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	unsigned := unsignedPositiveRelease(t)
	sum := sha256.Sum256(unsigned)
	sigBytes := ed25519.Sign(priv, unsigned)
	sig := SignatureEvidence{
		Alg:           SigAlgEd25519,
		KeyID:         "test-key",
		Payload:       SigPayload,
		PayloadSHA256: hex.EncodeToString(sum[:]),
		SignatureB64:  base64.StdEncoding.EncodeToString(sigBytes),
		SignedAt:      "2026-12-01T00:00:00Z",
	}
	if err := VerifySignature(unsigned, sig, pub); err != nil {
		t.Fatalf("VerifySignature: %v", err)
	}

	cacheDir := t.TempDir()
	cache := Cache{Dir: cacheDir}
	if err := cache.SaveVerified(unsigned, sig, pub); err != nil {
		t.Fatalf("SaveVerified: %v", err)
	}
	loaded, err := cache.LoadVerified(pub)
	if err != nil {
		t.Fatalf("LoadVerified: %v", err)
	}
	if loaded.Schema != SchemaModelReleaseV1 {
		t.Fatalf("loaded schema = %q", loaded.Schema)
	}
	if _, err := loaded.Model(SlugEmbedding); err != nil {
		t.Fatal(err)
	}

	// Offline reopen after "restart": new Cache handle, same dir.
	reopened, err := (Cache{Dir: cacheDir}).LoadVerified(pub)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if reopened.Status != StatusTest {
		t.Fatalf("status = %q", reopened.Status)
	}
}

func TestVerifySignatureNegative(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	unsigned := unsignedPositiveRelease(t)
	sum := sha256.Sum256(unsigned)
	goodSig := ed25519.Sign(priv, unsigned)
	base := SignatureEvidence{
		Alg:           SigAlgEd25519,
		KeyID:         "test-key",
		Payload:       SigPayload,
		PayloadSHA256: hex.EncodeToString(sum[:]),
		SignatureB64:  base64.StdEncoding.EncodeToString(goodSig),
	}

	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		raw  []byte
		sig  SignatureEvidence
		key  ed25519.PublicKey
		want string
	}{
		{
			name: "bad signature bytes",
			raw:  unsigned,
			sig: func() SignatureEvidence {
				s := base
				bad := append([]byte{}, goodSig...)
				bad[0] ^= 0xff
				s.SignatureB64 = base64.StdEncoding.EncodeToString(bad)
				return s
			}(),
			key:  pub,
			want: "verification failed",
		},
		{
			name: "wrong public key",
			raw:  unsigned,
			sig:  base,
			key:  otherPub,
			want: "verification failed",
		},
		{
			name: "payload hash mismatch",
			raw:  unsigned,
			sig: func() SignatureEvidence {
				s := base
				s.PayloadSHA256 = strings.Repeat("a", 64)
				return s
			}(),
			key:  pub,
			want: "payload_sha256 mismatch",
		},
		{
			name: "nested signature rejected",
			raw:  readTestdata(t, "positive/test-release.json"),
			sig:  base,
			key:  pub,
			want: "nested signature",
		},
		{
			name: "empty trust key",
			raw:  unsigned,
			sig:  base,
			key:  nil,
			want: "public key must be",
		},
		{
			name: "platform placeholder signature is not authentic",
			raw:  unsigned,
			sig: func() SignatureEvidence {
				var s SignatureEvidence
				if err := json.Unmarshal(readTestdata(t, "positive/test-release.sig.json"), &s); err != nil {
					t.Fatal(err)
				}
				return s
			}(),
			key:  pub,
			want: "payload_sha256 mismatch",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := VerifySignature(tc.raw, tc.sig, tc.key)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestCacheRejectsTamper(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	unsigned := unsignedPositiveRelease(t)
	sum := sha256.Sum256(unsigned)
	sig := SignatureEvidence{
		Alg:           SigAlgEd25519,
		KeyID:         "test-key",
		Payload:       SigPayload,
		PayloadSHA256: hex.EncodeToString(sum[:]),
		SignatureB64:  base64.StdEncoding.EncodeToString(ed25519.Sign(priv, unsigned)),
	}
	dir := t.TempDir()
	cache := Cache{Dir: dir}
	if err := cache.SaveVerified(unsigned, sig, pub); err != nil {
		t.Fatal(err)
	}
	// Tamper cached release body.
	path := filepath.Join(dir, cacheReleaseName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tampered := append([]byte{}, raw...)
	tampered[len(tampered)/2] ^= 0x01
	if err := os.WriteFile(path, tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.LoadVerified(pub); err == nil {
		t.Fatal("expected tamper to fail closed")
	}
}

func TestParseSignatureEvidence(t *testing.T) {
	sig, err := ParseSignatureEvidence(readTestdata(t, "positive/test-release.sig.json"))
	if err != nil {
		t.Fatal(err)
	}
	if sig.Alg != SigAlgEd25519 || sig.Payload != SigPayload {
		t.Fatalf("sig = %+v", sig)
	}
	_, err = ParseSignatureEvidence([]byte(`{"alg":"ed25519","key_id":"k","payload":"release.json","payload_sha256":"cc","signature_b64":"dGVzdA=="}`))
	if err == nil {
		t.Fatal("expected short signature evidence to fail")
	}
}

func unsignedPositiveRelease(t *testing.T) []byte {
	t.Helper()
	var body map[string]json.RawMessage
	if err := json.Unmarshal(readTestdata(t, "positive/test-release.json"), &body); err != nil {
		t.Fatal(err)
	}
	delete(body, "signature")
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}
