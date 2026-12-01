package signing

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/crypto"
)

func TestBuildProducesRecoverableSignature(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	wallet := strings.ToLower(crypto.PubkeyToAddress(key.PublicKey).Hex())
	privateKey := "0x" + hex.EncodeToString(crypto.FromECDSA(key))

	proof, err := Build(privateKey, strings.ToUpper(wallet), "nexus-grid", "host-1:abcd1234")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if proof.NodeID != "host-1:abcd1234" || proof.Challenge == "" {
		t.Fatalf("unexpected proof: %+v", proof)
	}
	issuedAt, err := time.Parse(time.RFC3339, proof.IssuedAt)
	if err != nil {
		t.Fatalf("issued_at: %v", err)
	}

	message := Message("nexus-grid", wallet, proof.NodeID, proof.Challenge, issuedAt)
	sig, err := hex.DecodeString(strings.TrimPrefix(proof.Signature, "0x"))
	if err != nil {
		t.Fatal(err)
	}
	if sig[64] >= 27 {
		sig[64] -= 27
	}
	pub, err := crypto.SigToPub(accounts.TextHash([]byte(message)), sig)
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if got := strings.ToLower(crypto.PubkeyToAddress(*pub).Hex()); got != wallet {
		t.Fatalf("recovered %s, want %s", got, wallet)
	}
}

func TestBuildRejectsMismatchedWallet(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	privateKey := hex.EncodeToString(crypto.FromECDSA(key))
	if _, err := Build(privateKey,
		"0x0000000000000000000000000000000000000002",
		"nexus-grid", "node-1"); err == nil {
		t.Fatal("Build accepted a key that does not own WALLET")
	}
}

func TestReceiptMessageAndSignRoundtrip(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	wallet := strings.ToLower(crypto.PubkeyToAddress(key.PublicKey).Hex())
	privateKey := "0x" + hex.EncodeToString(crypto.FromECDSA(key))

	issued := time.Date(2026, 12, 1, 10, 0, 5, 0, time.UTC)
	input := DigestSHA256([]byte(`{"input":["hi"]}`))
	output := DigestSHA256([]byte(`{"embeddings":[[0.1]]}`))
	if !strings.HasPrefix(input, "sha256:") || len(input) != len("sha256:")+64 {
		t.Fatalf("input digest = %q", input)
	}

	got, err := SignReceipt(privateKey, Receipt{
		Domain:       "nexus-grid",
		Wallet:       wallet,
		NodeID:       "miner-01:3f9a2c1b",
		AttemptID:    "task-emb-1",
		TaskID:       "task-emb-1",
		InputDigest:  input,
		OutputDigest: output,
		Model:        "bge-m3",
		Version:      "1.0.0",
		Backend:      "tei-embed",
		Nonce:        "nonce-abc",
		IssuedAt:     issued,
	})
	if err != nil {
		t.Fatalf("SignReceipt: %v", err)
	}
	if got.Signature == "" || got.IssuedAt.Format(time.RFC3339) != "2026-12-01T10:00:05Z" {
		t.Fatalf("unexpected receipt: %+v", got)
	}

	message := ReceiptMessage(
		"nexus-grid", wallet, got.NodeID, got.AttemptID, got.TaskID,
		got.InputDigest, got.OutputDigest, got.Model, got.Version, got.Backend,
		got.Nonce, got.IssuedAt,
	)
	wantPrefix := "NEXUS GRID task receipt\nDomain: nexus-grid\n"
	if !strings.HasPrefix(message, wantPrefix) {
		t.Fatalf("message = %q", message)
	}

	sig, err := hex.DecodeString(strings.TrimPrefix(got.Signature, "0x"))
	if err != nil {
		t.Fatal(err)
	}
	if len(sig) != 65 {
		t.Fatalf("signature length = %d", len(sig))
	}
	if sig[64] >= 27 {
		sig[64] -= 27
	}
	pub, err := crypto.SigToPub(accounts.TextHash([]byte(message)), sig)
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if recovered := strings.ToLower(crypto.PubkeyToAddress(*pub).Hex()); recovered != wallet {
		t.Fatalf("recovered %s, want %s", recovered, wallet)
	}
}
