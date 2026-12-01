package manifest

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	cacheReleaseName   = "release.json"
	cacheSignatureName = "release.json.sig"
)

// Cache stores a cryptographically verified unsigned release and its detached
// signature evidence for offline reopen.
type Cache struct {
	Dir string
}

// SaveVerified verifies unsignedJSON under pubKey, then atomically writes the
// release and signature into dir. Callers must supply the platform trust root;
// embedded keys are never trusted automatically.
func (c Cache) SaveVerified(unsignedJSON []byte, sig SignatureEvidence, pubKey ed25519.PublicKey) error {
	dir := strings.TrimSpace(c.Dir)
	if dir == "" {
		return fmt.Errorf("manifest: cache directory is empty")
	}
	if err := VerifySignature(unsignedJSON, sig, pubKey); err != nil {
		return err
	}
	if _, err := ParseRelease(attachSignature(unsignedJSON, sig)); err != nil {
		return fmt.Errorf("manifest: verified payload failed structural checks: %w", err)
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("manifest: create cache dir: %w", err)
	}

	sigRaw, err := json.Marshal(sig)
	if err != nil {
		return fmt.Errorf("manifest: encode signature evidence: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(dir, cacheReleaseName), unsignedJSON); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, cacheSignatureName), append(sigRaw, '\n')); err != nil {
		return err
	}
	return nil
}

// LoadVerified re-reads a cached release, re-checks payload_sha256 and the
// Ed25519 signature against pubKey, then returns the structurally validated
// Release. Tampered or incomplete cache entries fail closed.
func (c Cache) LoadVerified(pubKey ed25519.PublicKey) (Release, error) {
	dir := strings.TrimSpace(c.Dir)
	if dir == "" {
		return Release{}, fmt.Errorf("manifest: cache directory is empty")
	}
	unsignedJSON, err := os.ReadFile(filepath.Join(dir, cacheReleaseName))
	if err != nil {
		return Release{}, fmt.Errorf("manifest: read cached release: %w", err)
	}
	sigRaw, err := os.ReadFile(filepath.Join(dir, cacheSignatureName))
	if err != nil {
		return Release{}, fmt.Errorf("manifest: read cached signature: %w", err)
	}
	sig, err := ParseSignatureEvidence(sigRaw)
	if err != nil {
		return Release{}, err
	}
	if err := VerifySignature(unsignedJSON, sig, pubKey); err != nil {
		return Release{}, err
	}
	release, err := ParseRelease(attachSignature(unsignedJSON, sig))
	if err != nil {
		return Release{}, err
	}
	return release, nil
}

// attachSignature builds a temporary combined document so ParseRelease can
// validate the nested signature object shape. Cryptographic verify already ran
// over the unsigned bytes alone; this re-encoding is not used as a signed payload.
func attachSignature(unsignedJSON []byte, sig SignatureEvidence) []byte {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(unsignedJSON, &body); err != nil {
		return unsignedJSON
	}
	rawSig, err := json.Marshal(sig)
	if err != nil {
		return unsignedJSON
	}
	body["signature"] = json.RawMessage(rawSig)
	out, err := json.Marshal(body)
	if err != nil {
		return unsignedJSON
	}
	return out
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("manifest: create temp file: %w", err)
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("manifest: write temp file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("manifest: chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("manifest: close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("manifest: publish cache file: %w", err)
	}
	ok = true
	return nil
}
