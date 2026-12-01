package localstate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func sampleDeployment() Deployment {
	return Deployment{
		NodeID:        "node-1",
		ModelSlug:     "bge-m3",
		ModelVersion:  "1.0.0",
		ImageDigest:   "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		WeightsDigest: "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Status:        DeploymentRunning,
		UpdatedAt:     time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC),
	}
}

func sampleReceipt(attempt string) Receipt {
	return Receipt{
		AttemptID:    attempt,
		TaskID:       "task-" + attempt,
		ModelSlug:    "bge-m3",
		ModelVersion: "1.0.0",
		Backend:      "tei-embed",
		NodeID:       "node-1",
		InputDigest:  "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		OutputDigest: "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
		Nonce:        "nonce-" + attempt,
		IssuedAt:     "2026-12-01T10:00:05Z",
		Signature:    "0x1111",
		LatencyMS:    12,
	}
}

func TestStatePersistsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")

	store, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	deployment := sampleDeployment()
	if err := store.SaveDeployment(ctx, deployment); err != nil {
		t.Fatalf("SaveDeployment: %v", err)
	}
	if err := store.EnqueueReceipt(ctx, sampleReceipt("attempt-1")); err != nil {
		t.Fatalf("EnqueueReceipt: %v", err)
	}
	if version, err := store.SchemaVersion(ctx); err != nil || version != SchemaVersion {
		t.Fatalf("SchemaVersion = %d, %v; want %d", version, err, SchemaVersion)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	store, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer store.Close()

	gotDeployment, ok, err := store.Deployment(ctx, deployment.NodeID, deployment.ModelSlug)
	if err != nil || !ok {
		t.Fatalf("Deployment after restart = %+v, %v, %v", gotDeployment, ok, err)
	}
	if !gotDeployment.UpdatedAt.Equal(deployment.UpdatedAt) {
		t.Errorf("UpdatedAt = %s, want %s", gotDeployment.UpdatedAt, deployment.UpdatedAt)
	}
	if gotDeployment.ImageDigest != deployment.ImageDigest {
		t.Errorf("ImageDigest = %q", gotDeployment.ImageDigest)
	}

	receipt, ok, err := store.Receipt(ctx, "attempt-1")
	if err != nil || !ok {
		t.Fatalf("Receipt after restart = %+v, %v, %v", receipt, ok, err)
	}
	if receipt.Status != ReceiptPending || receipt.TaskID != "task-attempt-1" {
		t.Errorf("receipt = %+v", receipt)
	}
	if receipt.CreatedAt.IsZero() {
		t.Error("CreatedAt was not persisted")
	}
}

func TestOutboxDeduplicatesAcksAndReplays(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	if err := store.EnqueueReceipt(ctx, sampleReceipt("attempt-1")); err != nil {
		t.Fatalf("EnqueueReceipt 1: %v", err)
	}
	if err := store.EnqueueReceipt(ctx, sampleReceipt("attempt-2")); err != nil {
		t.Fatalf("EnqueueReceipt 2: %v", err)
	}
	if err := store.EnqueueReceipt(ctx, sampleReceipt("attempt-1")); !errors.Is(err, ErrDuplicateReceipt) {
		t.Fatalf("duplicate enqueue error = %v, want ErrDuplicateReceipt", err)
	}

	pending, err := store.PendingReceipts(ctx, 0)
	if err != nil {
		t.Fatalf("PendingReceipts: %v", err)
	}
	if len(pending) != 2 {
		t.Fatalf("pending = %d, want 2", len(pending))
	}
	if pending[0].NodeID == "" || pending[0].Nonce == "" || pending[0].Backend == "" {
		t.Fatalf("v3 fields missing on pending: %+v", pending[0])
	}

	if err := store.AckReceipt(ctx, "attempt-1"); err != nil {
		t.Fatalf("AckReceipt: %v", err)
	}
	if err := store.AckReceipt(ctx, "attempt-1"); err != nil {
		t.Fatalf("repeated AckReceipt: %v", err)
	}
	if err := store.AckReceipt(ctx, "attempt-missing"); !errors.Is(err, ErrReceiptNotFound) {
		t.Fatalf("ack unknown error = %v, want ErrReceiptNotFound", err)
	}

	pending, err = store.PendingReceipts(ctx, 0)
	if err != nil {
		t.Fatalf("PendingReceipts: %v", err)
	}
	if len(pending) != 1 || pending[0].AttemptID != "attempt-2" {
		t.Fatalf("pending after ack = %+v", pending)
	}

	acked, ok, err := store.Receipt(ctx, "attempt-1")
	if err != nil || !ok || acked.Status != ReceiptAcked || acked.AckedAt.IsZero() {
		t.Fatalf("acked receipt = %+v, %v, %v", acked, ok, err)
	}

	if _, err := store.PendingReceipts(ctx, 1); err != nil {
		t.Fatalf("PendingReceipts limited: %v", err)
	}
}

func TestRejectReceiptStopsReplay(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	if err := store.EnqueueReceipt(ctx, sampleReceipt("attempt-r")); err != nil {
		t.Fatalf("EnqueueReceipt: %v", err)
	}
	store.RememberFrame("attempt-r", []byte(`{"type":"result"}`))

	if err := store.RejectReceipt(ctx, "attempt-r", "output_digest_mismatch"); err != nil {
		t.Fatalf("RejectReceipt: %v", err)
	}
	if err := store.RejectReceipt(ctx, "attempt-r", "again"); err != nil {
		t.Fatalf("repeated RejectReceipt: %v", err)
	}

	pending, err := store.PendingReceipts(ctx, 0)
	if err != nil {
		t.Fatalf("PendingReceipts: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending after reject = %+v", pending)
	}
	got, ok, err := store.Receipt(ctx, "attempt-r")
	if err != nil || !ok || got.Status != ReceiptRejected || got.ErrorCode != "output_digest_mismatch" {
		t.Fatalf("rejected receipt = %+v, %v, %v", got, ok, err)
	}
	if _, ok := store.Frame("attempt-r"); ok {
		t.Fatal("frame should be forgotten after reject")
	}
}

func TestUpgradeFromVersion2PreservesData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")

	db := openRaw(t, path)
	for _, m := range migrations[:2] {
		for _, statement := range m.statements {
			if _, err := db.Exec(statement); err != nil {
				t.Fatalf("apply schema v%d: %v", m.version, err)
			}
		}
	}
	if _, err := db.Exec("PRAGMA user_version = 2"); err != nil {
		t.Fatalf("set user_version: %v", err)
	}
	if _, err := db.Exec(`
		INSERT INTO receipt_outbox
			(attempt_id, task_id, status, created_at, error_code)
		VALUES ('attempt-v2', 'task-v2', 'pending', 2000, '')`); err != nil {
		t.Fatalf("insert receipt: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}

	store, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open with upgrade: %v", err)
	}
	defer store.Close()

	version, err := store.SchemaVersion(ctx)
	if err != nil || version != SchemaVersion {
		t.Fatalf("SchemaVersion = %d, %v; want %d", version, err, SchemaVersion)
	}
	receipt, ok, err := store.Receipt(ctx, "attempt-v2")
	if err != nil || !ok {
		t.Fatalf("v2 receipt after upgrade = %+v, %v, %v", receipt, ok, err)
	}
	if receipt.NodeID != "" || receipt.Nonce != "" || receipt.Backend != "" {
		t.Errorf("upgraded v3 fields = %+v, want empty defaults", receipt)
	}
}

func TestUpgradeFromVersion1PreservesData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")

	db := openRaw(t, path)
	for _, statement := range migrations[0].statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("apply v1 schema: %v", err)
		}
	}
	if _, err := db.Exec("PRAGMA user_version = 1"); err != nil {
		t.Fatalf("set user_version: %v", err)
	}
	if _, err := db.Exec(`
		INSERT INTO deployments
			(node_id, model_slug, model_version, image_digest, weights_digest, status, updated_at)
		VALUES ('node-1', 'bge-m3', '1.0.0', '', '', 'running', 1000)`); err != nil {
		t.Fatalf("insert deployment: %v", err)
	}
	if _, err := db.Exec(`
		INSERT INTO receipt_outbox
			(attempt_id, task_id, status, created_at)
		VALUES ('attempt-old', 'task-old', 'pending', 1000)`); err != nil {
		t.Fatalf("insert receipt: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}

	store, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open with upgrade: %v", err)
	}
	defer store.Close()

	version, err := store.SchemaVersion(ctx)
	if err != nil || version != SchemaVersion {
		t.Fatalf("SchemaVersion = %d, %v; want %d", version, err, SchemaVersion)
	}
	if _, ok, err := store.Deployment(ctx, "node-1", "bge-m3"); err != nil || !ok {
		t.Fatalf("v1 deployment after upgrade = %v, %v", ok, err)
	}
	receipt, ok, err := store.Receipt(ctx, "attempt-old")
	if err != nil || !ok {
		t.Fatalf("v1 receipt after upgrade = %+v, %v, %v", receipt, ok, err)
	}
	if receipt.ErrorCode != "" {
		t.Errorf("upgraded ErrorCode = %q, want empty", receipt.ErrorCode)
	}
}

func TestRefusesNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")

	db := openRaw(t, path)
	if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d", SchemaVersion+1)); err != nil {
		t.Fatalf("set user_version: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if _, err := Open(context.Background(), path); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("Open newer schema error = %v, want ErrNewerSchema", err)
	}
}

func TestCorruptFileIsRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	if err := os.WriteFile(path, []byte("this is not a sqlite database"), 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}

	store, err := Open(context.Background(), path)
	if store != nil {
		store.Close()
		t.Fatal("Open returned a store for a corrupt file")
	}
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Open corrupt error = %v, want ErrCorrupt", err)
	}
}

func TestEmptyFileIsInitialized(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "state.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("write empty file: %v", err)
	}

	store, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open empty file: %v", err)
	}
	defer store.Close()
	if version, err := store.SchemaVersion(context.Background()); err != nil || version != SchemaVersion {
		t.Fatalf("SchemaVersion = %d, %v", version, err)
	}
}

func TestDiskFullPausesWritesWithoutPanicking(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	var pages int
	if err := store.db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatalf("page_count: %v", err)
	}
	var maxPages int
	if err := store.db.QueryRowContext(ctx, fmt.Sprintf("PRAGMA max_page_count = %d", pages)).Scan(&maxPages); err != nil {
		t.Fatalf("set max_page_count: %v", err)
	}
	if maxPages > pages {
		t.Fatalf("max_page_count = %d, page_count = %d; the limit did not apply", maxPages, pages)
	}

	var lastErr error
	for i := 0; i < 5000; i++ {
		lastErr = store.EnqueueReceipt(ctx, sampleReceipt(fmt.Sprintf("attempt-%04d", i)))
		if lastErr != nil {
			break
		}
	}
	if lastErr == nil {
		t.Fatal("writes never hit the page limit; disk-full path was not exercised")
	}
	if !errors.Is(lastErr, ErrDiskFull) {
		t.Fatalf("write error = %v, want ErrDiskFull", lastErr)
	}
	if !errors.Is(lastErr, ErrUnavailable) {
		t.Fatalf("write error = %v, want ErrUnavailable on top of ErrDiskFull", lastErr)
	}
	if !store.Degraded() {
		t.Fatal("store did not enter the degraded state")
	}
	if err := store.EnqueueReceipt(ctx, sampleReceipt("attempt-after")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("write after disk full = %v, want ErrUnavailable", err)
	}

	// Reads keep working so already committed evidence stays inspectable.
	if _, err := store.PendingReceipts(ctx, 5); err != nil {
		t.Fatalf("read after disk full: %v", err)
	}
}

func TestReceiptSchemaStoresNoRawContent(t *testing.T) {
	store := openTestStore(t)

	rows, err := store.db.Query("PRAGMA table_info(receipt_outbox)")
	if err != nil {
		t.Fatalf("table_info: %v", err)
	}
	defer rows.Close()

	var columns []string
	for rows.Next() {
		var (
			cid       int
			name      string
			columnTyp string
			notNull   int
			defaultV  sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &columnTyp, &notNull, &defaultV, &pk); err != nil {
			t.Fatalf("scan table_info: %v", err)
		}
		columns = append(columns, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("table_info rows: %v", err)
	}
	sort.Strings(columns)

	want := []string{
		"acked_at", "attempt_id", "backend", "created_at", "error_code", "input_digest",
		"issued_at", "latency_ms", "model_slug", "model_version", "node_id", "nonce",
		"output_digest", "signature", "status", "task_id",
	}
	if len(columns) != len(want) {
		t.Fatalf("outbox columns = %v, want %v", columns, want)
	}
	for i := range want {
		if columns[i] != want[i] {
			t.Fatalf("outbox columns = %v, want %v", columns, want)
		}
	}
	for _, forbidden := range []string{"payload", "input", "output", "result", "private_key", "result_json"} {
		for _, column := range columns {
			if column == forbidden {
				t.Fatalf("outbox must not persist raw IO column %q", forbidden)
			}
		}
	}
}

func TestValidation(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	if err := store.EnqueueReceipt(ctx, Receipt{TaskID: "task"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty attempt id error = %v", err)
	}
	if err := store.EnqueueReceipt(ctx, Receipt{AttemptID: "attempt"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty task id error = %v", err)
	}
	if err := store.EnqueueReceipt(ctx, Receipt{AttemptID: "a", TaskID: "t", Status: ReceiptAcked}); !errors.Is(err, ErrInvalid) {
		t.Errorf("acked enqueue error = %v", err)
	}
	if err := store.SaveDeployment(ctx, Deployment{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty deployment error = %v", err)
	}
	bad := sampleDeployment()
	bad.Status = "unknown"
	if err := store.SaveDeployment(ctx, bad); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad status error = %v", err)
	}
}

// TestProcessKillKeepsCommittedEvidence starts a child process that opens the
// database, commits a receipt and then stays alive, kills it with SIGKILL, and
// verifies the committed evidence survives with an intact database.
func TestProcessKillKeepsCommittedEvidence(t *testing.T) {
	if os.Getenv("GO_LOCALSTATE_HELPER") == "1" {
		t.Skip("helper process")
	}

	path := filepath.Join(t.TempDir(), "state.db")
	ready := path + ".ready"

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(),
		"GO_LOCALSTATE_HELPER=1",
		"GO_LOCALSTATE_HELPER_PATH="+path,
	)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("helper did not become ready")
		}
		time.Sleep(20 * time.Millisecond)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_ = cmd.Wait()

	ctx := context.Background()
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open after SIGKILL: %v", err)
	}
	defer store.Close()

	receipt, ok, err := store.Receipt(ctx, "attempt-committed")
	if err != nil || !ok {
		t.Fatalf("committed receipt after SIGKILL = %+v, %v, %v", receipt, ok, err)
	}
	if err := store.Check(ctx); err != nil {
		t.Fatalf("integrity check after SIGKILL: %v", err)
	}
}

// TestHelperProcess is the child half of TestProcessKillKeepsCommittedEvidence.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_LOCALSTATE_HELPER") != "1" {
		return
	}
	path := os.Getenv("GO_LOCALSTATE_HELPER_PATH")
	store, err := Open(context.Background(), path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper open:", err)
		os.Exit(2)
	}
	if err := store.EnqueueReceipt(context.Background(), sampleReceipt("attempt-committed")); err != nil {
		fmt.Fprintln(os.Stderr, "helper enqueue:", err)
		os.Exit(3)
	}
	if err := os.WriteFile(path+".ready", []byte("ready"), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "helper ready:", err)
		os.Exit(4)
	}
	for {
		time.Sleep(time.Hour)
	}
}

func openRaw(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		t.Fatalf("ping raw db: %v", err)
	}
	return db
}
