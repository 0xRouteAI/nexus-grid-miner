// Package signing proves a miner owns the wallet it registers with.
//
// The payload is a domain-separated EIP-191 message, the same one the control
// plane rebuilds in internal/auth. The challenge is generated per connection,
// and the server also bounds issued_at, so a captured frame is only
// replayable inside that window — and replaying it can only impersonate the
// same wallet, which cannot redirect the wallet's points.
package signing

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// Proof is the registration identity sent in the register frame.
type Proof struct {
	NodeID    string
	Signature string
	IssuedAt  string
	Challenge string
}

// Message builds the exact EIP-191 payload. The server verifies this text byte
// for byte; changing it breaks every deployed agent (see docs/INTERFACES.md).
func Message(domain, wallet, nodeID, challenge string, issuedAt time.Time) string {
	return fmt.Sprintf(
		"NEXUS GRID miner registration\nDomain: %s\nWallet: %s\nNode ID: %s\nChallenge: %s\nIssued At: %s",
		domain, wallet, nodeID, challenge, issuedAt.UTC().Format(time.RFC3339),
	)
}

// NewChallenge returns 16 random bytes as hex.
func NewChallenge() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate challenge: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

// Build validates the private key against the configured wallet and signs a
// fresh registration proof.
func Build(privateKeyHex, wallet, domain, nodeID string) (Proof, error) {
	keyHex := strings.TrimPrefix(strings.TrimSpace(privateKeyHex), "0x")
	if keyHex == "" {
		return Proof{}, fmt.Errorf("MINER_PRIVATE_KEY is empty")
	}
	key, err := crypto.HexToECDSA(keyHex)
	if err != nil {
		return Proof{}, fmt.Errorf("MINER_PRIVATE_KEY is not a valid secp256k1 key: %w", err)
	}
	derived := strings.ToLower(crypto.PubkeyToAddress(key.PublicKey).Hex())
	if !common.IsHexAddress(wallet) {
		return Proof{}, fmt.Errorf("WALLET %q is not a valid address", wallet)
	}
	expected := strings.ToLower(common.HexToAddress(wallet).Hex())
	if derived != expected {
		return Proof{}, fmt.Errorf(
			"MINER_PRIVATE_KEY belongs to %s, not WALLET %s", derived, expected)
	}
	if strings.TrimSpace(domain) == "" {
		return Proof{}, fmt.Errorf("MINER_SIGNATURE_DOMAIN is empty")
	}
	if strings.TrimSpace(nodeID) == "" {
		return Proof{}, fmt.Errorf("NODE_ID is empty")
	}

	challenge, err := NewChallenge()
	if err != nil {
		return Proof{}, err
	}
	issuedAt := time.Now().UTC().Truncate(time.Second)
	message := Message(domain, derived, nodeID, challenge, issuedAt)
	signature, err := crypto.Sign(accounts.TextHash([]byte(message)), key)
	if err != nil {
		return Proof{}, fmt.Errorf("sign registration: %w", err)
	}
	// Personal-sign wallets and the server both accept 27/28; emitting
	// the wallet-style id keeps captured frames compatible with ethers tooling.
	signature[64] += 27

	return Proof{
		NodeID:    nodeID,
		Signature: "0x" + hex.EncodeToString(signature),
		IssuedAt:  issuedAt.Format(time.RFC3339),
		Challenge: challenge,
	}, nil
}

// Receipt is a v3 signed result receipt (ADR-0014): the fields the agent
// attaches to a successful result frame. The server rebuilds the same
// message byte for byte and recovers the signer, so any change here must
// land together with the control plane's receiptMessage.
type Receipt struct {
	AttemptID    string
	TaskID       string
	InputDigest  string
	OutputDigest string
	Model        string
	Version      string
	Backend      string
	NodeID       string
	Nonce        string
	IssuedAt     string
	Signature    string
}

// DigestSHA256 renders raw bytes as the canonical "sha256:<hex>" digest the
// receipt carries (auth.DigestSHA256 parity on the control plane).
func DigestSHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ReceiptMessage builds the exact EIP-191 payload for a task receipt. It
// mirrors receiptMessage in server/bun-server/src/signing.ts field for field.
func ReceiptMessage(domain, wallet, nodeID, attemptID, taskID, inputDigest, outputDigest, model, version, backend, nonce string, issuedAt time.Time) string {
	return fmt.Sprintf(
		"NEXUS GRID task receipt\nDomain: %s\nWallet: %s\nNode ID: %s\nAttempt ID: %s\nTask ID: %s\nInput Digest: %s\nOutput Digest: %s\nModel: %s\nVersion: %s\nBackend: %s\nNonce: %s\nIssued At: %s",
		domain, wallet, nodeID, attemptID, taskID, inputDigest, outputDigest, model, version, backend, nonce, issuedAt.UTC().Format(time.RFC3339),
	)
}

// SignReceipt signs one task receipt with the miner wallet key. The digest
// inputs must already hold the canonical bytes: the server re-derives both
// digests from the dispatched payload and the received result bytes and
// rejects the frame on any mismatch, before it ever checks the signature.
func SignReceipt(privateKeyHex, wallet, domain, nodeID, attemptID, taskID, inputDigest, outputDigest, model, version, backend string) (Receipt, error) {
	keyHex := strings.TrimPrefix(strings.TrimSpace(privateKeyHex), "0x")
	if keyHex == "" {
		return Receipt{}, fmt.Errorf("MINER_PRIVATE_KEY is empty")
	}
	key, err := crypto.HexToECDSA(keyHex)
	if err != nil {
		return Receipt{}, fmt.Errorf("MINER_PRIVATE_KEY is not a valid secp256k1 key: %w", err)
	}
	derived := strings.ToLower(crypto.PubkeyToAddress(key.PublicKey).Hex())
	if !common.IsHexAddress(wallet) {
		return Receipt{}, fmt.Errorf("WALLET %q is not a valid address", wallet)
	}
	expected := strings.ToLower(common.HexToAddress(wallet).Hex())
	if derived != expected {
		return Receipt{}, fmt.Errorf(
			"MINER_PRIVATE_KEY belongs to %s, not WALLET %s", derived, expected)
	}
	if strings.TrimSpace(domain) == "" {
		return Receipt{}, fmt.Errorf("MINER_SIGNATURE_DOMAIN is empty")
	}
	if strings.TrimSpace(nodeID) == "" {
		return Receipt{}, fmt.Errorf("NODE_ID is empty")
	}
	if strings.TrimSpace(attemptID) == "" {
		return Receipt{}, fmt.Errorf("attempt id is empty")
	}
	if strings.TrimSpace(inputDigest) == "" || strings.TrimSpace(outputDigest) == "" {
		return Receipt{}, fmt.Errorf("receipt digests are required")
	}

	nonceRaw := make([]byte, 16)
	if _, err := rand.Read(nonceRaw); err != nil {
		return Receipt{}, fmt.Errorf("generate receipt nonce: %w", err)
	}
	nonce := hex.EncodeToString(nonceRaw)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	message := ReceiptMessage(domain, derived, nodeID, attemptID, taskID, inputDigest, outputDigest, model, version, backend, nonce, issuedAt)
	signature, err := crypto.Sign(accounts.TextHash([]byte(message)), key)
	if err != nil {
		return Receipt{}, fmt.Errorf("sign receipt: %w", err)
	}
	signature[64] += 27

	return Receipt{
		AttemptID:    attemptID,
		TaskID:       taskID,
		InputDigest:  inputDigest,
		OutputDigest: outputDigest,
		Model:        model,
		Version:      version,
		Backend:      backend,
		NodeID:       nodeID,
		Nonce:        nonce,
		IssuedAt:     issuedAt.Format(time.RFC3339),
		Signature:    "0x" + hex.EncodeToString(signature),
	}, nil
}
