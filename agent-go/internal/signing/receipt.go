package signing

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// Receipt is the signed v3 task receipt binding (ADR-0014 / platform auth.ReceiptFields).
type Receipt struct {
	Domain       string
	Wallet       string
	NodeID       string
	AttemptID    string
	TaskID       string
	InputDigest  string
	OutputDigest string
	Model        string
	Version      string
	Backend      string
	Nonce        string
	IssuedAt     time.Time
	Signature    string
}

// DigestSHA256 returns the canonical `sha256:<hex>` digest of raw bytes.
// Digests bind the raw task payload JSON / raw result JSON (platform DigestSHA256).
func DigestSHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ReceiptMessage is the exact EIP-191 payload signed for a v3 task receipt.
// It must match platform auth.ReceiptMessage byte-for-byte.
func ReceiptMessage(
	domain, wallet, nodeID, attemptID, taskID,
	inputDigest, outputDigest, model, version, backend, nonce string,
	issuedAt time.Time,
) string {
	return fmt.Sprintf(
		"NEXUS GRID task receipt\nDomain: %s\nWallet: %s\nNode ID: %s\nAttempt ID: %s\nTask ID: %s\nInput Digest: %s\nOutput Digest: %s\nModel: %s\nVersion: %s\nBackend: %s\nNonce: %s\nIssued At: %s",
		domain,
		wallet,
		nodeID,
		attemptID,
		taskID,
		inputDigest,
		outputDigest,
		model,
		version,
		backend,
		nonce,
		issuedAt.UTC().Format(time.RFC3339),
	)
}

// SignReceipt validates the private key against wallet and signs a fresh receipt.
// Signature format matches registration: 0x + 65 bytes with recovery id 27/28.
func SignReceipt(privateKeyHex string, receipt Receipt) (Receipt, error) {
	keyHex := strings.TrimPrefix(strings.TrimSpace(privateKeyHex), "0x")
	if keyHex == "" {
		return Receipt{}, fmt.Errorf("MINER_PRIVATE_KEY is empty")
	}
	key, err := crypto.HexToECDSA(keyHex)
	if err != nil {
		return Receipt{}, fmt.Errorf("MINER_PRIVATE_KEY is not a valid secp256k1 key: %w", err)
	}
	derived := strings.ToLower(crypto.PubkeyToAddress(key.PublicKey).Hex())
	if !common.IsHexAddress(receipt.Wallet) {
		return Receipt{}, fmt.Errorf("WALLET %q is not a valid address", receipt.Wallet)
	}
	expected := strings.ToLower(common.HexToAddress(receipt.Wallet).Hex())
	if derived != expected {
		return Receipt{}, fmt.Errorf(
			"MINER_PRIVATE_KEY belongs to %s, not WALLET %s", derived, expected)
	}
	if strings.TrimSpace(receipt.Domain) == "" {
		return Receipt{}, fmt.Errorf("MINER_SIGNATURE_DOMAIN is empty")
	}
	if strings.TrimSpace(receipt.NodeID) == "" {
		return Receipt{}, fmt.Errorf("NODE_ID is empty")
	}
	if strings.TrimSpace(receipt.AttemptID) == "" {
		return Receipt{}, fmt.Errorf("attempt_id is empty")
	}
	if strings.TrimSpace(receipt.TaskID) == "" {
		return Receipt{}, fmt.Errorf("task_id is empty")
	}
	if strings.TrimSpace(receipt.InputDigest) == "" {
		return Receipt{}, fmt.Errorf("input_digest is empty")
	}
	if strings.TrimSpace(receipt.OutputDigest) == "" {
		return Receipt{}, fmt.Errorf("output_digest is empty")
	}
	if strings.TrimSpace(receipt.Model) == "" {
		return Receipt{}, fmt.Errorf("model is empty")
	}

	nonce := strings.TrimSpace(receipt.Nonce)
	if nonce == "" {
		nonce, err = NewChallenge()
		if err != nil {
			return Receipt{}, err
		}
	}
	issuedAt := receipt.IssuedAt
	if issuedAt.IsZero() {
		issuedAt = time.Now().UTC().Truncate(time.Second)
	} else {
		issuedAt = issuedAt.UTC().Truncate(time.Second)
	}

	message := ReceiptMessage(
		receipt.Domain,
		derived,
		receipt.NodeID,
		receipt.AttemptID,
		receipt.TaskID,
		receipt.InputDigest,
		receipt.OutputDigest,
		receipt.Model,
		receipt.Version,
		receipt.Backend,
		nonce,
		issuedAt,
	)
	signature, err := crypto.Sign(accounts.TextHash([]byte(message)), key)
	if err != nil {
		return Receipt{}, fmt.Errorf("sign receipt: %w", err)
	}
	signature[64] += 27

	return Receipt{
		Domain:       receipt.Domain,
		Wallet:       derived,
		NodeID:       receipt.NodeID,
		AttemptID:    receipt.AttemptID,
		TaskID:       receipt.TaskID,
		InputDigest:  receipt.InputDigest,
		OutputDigest: receipt.OutputDigest,
		Model:        receipt.Model,
		Version:      receipt.Version,
		Backend:      receipt.Backend,
		Nonce:        nonce,
		IssuedAt:     issuedAt,
		Signature:    "0x" + hex.EncodeToString(signature),
	}, nil
}
