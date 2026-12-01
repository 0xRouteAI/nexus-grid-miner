package manifest

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// VerifySignature checks that sig is a valid Ed25519 signature over the exact
// unsigned release JSON bytes, and that payload_sha256 matches those bytes.
// pubKey must be the explicitly configured platform trust root; this package
// never invents or falls back to production keys. Embedded public_key_b64 in
// sig is ignored for trust decisions.
func VerifySignature(releaseUnsignedJSON []byte, sig SignatureEvidence, pubKey ed25519.PublicKey) error {
	if len(pubKey) != ed25519.PublicKeySize {
		return fmt.Errorf("manifest: platform public key must be %d bytes", ed25519.PublicKeySize)
	}
	if err := validateSignatureShape(sig); err != nil {
		return err
	}
	if len(releaseUnsignedJSON) == 0 {
		return fmt.Errorf("manifest: unsigned payload is empty")
	}
	if err := rejectNestedSignature(releaseUnsignedJSON); err != nil {
		return err
	}

	sum := sha256.Sum256(releaseUnsignedJSON)
	got := hex.EncodeToString(sum[:])
	if got != sig.PayloadSHA256 {
		return fmt.Errorf("manifest: payload_sha256 mismatch")
	}

	sigBytes, err := base64.StdEncoding.DecodeString(sig.SignatureB64)
	if err != nil {
		return fmt.Errorf("manifest: decode signature: %w", err)
	}
	if len(sigBytes) != ed25519.SignatureSize {
		return fmt.Errorf("manifest: signature must be %d bytes", ed25519.SignatureSize)
	}
	if !ed25519.Verify(pubKey, releaseUnsignedJSON, sigBytes) {
		return fmt.Errorf("manifest: ed25519 signature verification failed")
	}
	return nil
}

// ParseSignatureEvidence decodes a detached release.json.sig object.
func ParseSignatureEvidence(raw []byte) (SignatureEvidence, error) {
	var sig SignatureEvidence
	if err := json.Unmarshal(raw, &sig); err != nil {
		return SignatureEvidence{}, fmt.Errorf("manifest: decode signature evidence: %w", err)
	}
	if err := validateSignatureShape(sig); err != nil {
		return SignatureEvidence{}, err
	}
	return sig, nil
}

// UnsignedPayloadSHA256 returns the lowercase hex SHA-256 of unsigned bytes.
func UnsignedPayloadSHA256(releaseUnsignedJSON []byte) string {
	sum := sha256.Sum256(releaseUnsignedJSON)
	return hex.EncodeToString(sum[:])
}

func rejectNestedSignature(raw []byte) error {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return fmt.Errorf("manifest: unsigned payload is not JSON: %w", err)
	}
	if _, ok := probe["signature"]; ok {
		return fmt.Errorf("manifest: unsigned payload must not contain nested signature")
	}
	if schema, ok := probe["schema"]; ok {
		var s string
		if err := json.Unmarshal(schema, &s); err == nil && s != SchemaModelReleaseV1 {
			return fmt.Errorf("manifest: unsigned payload schema %q", s)
		}
	}
	return nil
}
