// Package localstate persists the miner's local deployment state and the
// receipt outbox in one SQLite database.
//
// It is local-only by design: it never talks to the platform database, never
// stores wallet keys, and never stores raw task inputs or raw model outputs.
// Receipts keep digests, identifiers and the signature, so a replay can prove
// what was executed without persisting user content. The database is not a
// ledger; billing and settlement stay in PostgreSQL.
package localstate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver: no cgo in the agent image
)

// SchemaVersion is the newest schema this package migrates to.
const SchemaVersion = 3

var (
	// ErrInvalid marks a rejected value before it reaches SQLite.
	ErrInvalid = errors.New("localstate: invalid value")
	// ErrCorrupt marks a database whose header or integrity check failed.
	ErrCorrupt = errors.New("localstate: database is corrupt")
	// ErrDiskFull marks SQLITE_FULL: the database cannot grow.
	ErrDiskFull = errors.New("localstate: disk is full")
	// ErrUnavailable marks a store that paused writes after a failed write.
	ErrUnavailable = errors.New("localstate: local state paused after a write failure")
	// ErrNewerSchema marks a database written by a newer agent build.
	ErrNewerSchema = errors.New("localstate: database schema is newer than this agent")
	// ErrDuplicateReceipt means the attempt is already in the outbox.
	ErrDuplicateReceipt = errors.New("localstate: receipt already recorded")
	// ErrReceiptNotFound means the attempt is unknown to the outbox.
	ErrReceiptNotFound = errors.New("localstate: receipt not found")
)

const sqliteHeader = "SQLite format 3\x00"

// Store is a single-process SQLite handle. Writes are serialized through one
// connection, which is all a one-GPU agent needs.
type Store struct {
	db   *sql.DB
	path string

	mu       sync.Mutex
	degraded bool

	// frames holds marshaled ClientResult bodies for pending receipts while
	// this process is alive. SQLite never stores raw IO; reconnect replay
	// within the same process uses these frames. After a crash the digests
	// and signature remain as evidence, but the body cannot be reconstructed.
	frames map[string][]byte
}

type migration struct {
	version    int
	statements []string
}

// migrations is append-only. Never edit a released migration: an upgrade test
// creates a v1 database and reopens it with the current code.
var migrations = []migration{
	{
		version: 1,
		statements: []string{
			`CREATE TABLE IF NOT EXISTS deployments (
				node_id        TEXT NOT NULL,
				model_slug     TEXT NOT NULL,
				model_version  TEXT NOT NULL,
				image_digest   TEXT NOT NULL DEFAULT '',
				weights_digest TEXT NOT NULL DEFAULT '',
				status         TEXT NOT NULL,
				updated_at     INTEGER NOT NULL,
				PRIMARY KEY (node_id, model_slug)
			)`,
			`CREATE TABLE IF NOT EXISTS receipt_outbox (
				attempt_id    TEXT PRIMARY KEY,
				task_id       TEXT NOT NULL,
				model_slug    TEXT NOT NULL DEFAULT '',
				model_version TEXT NOT NULL DEFAULT '',
				input_digest  TEXT NOT NULL DEFAULT '',
				output_digest TEXT NOT NULL DEFAULT '',
				signature     TEXT NOT NULL DEFAULT '',
				status        TEXT NOT NULL,
				created_at    INTEGER NOT NULL,
				acked_at      INTEGER NOT NULL DEFAULT 0
			)`,
			`CREATE INDEX IF NOT EXISTS receipt_outbox_pending
				ON receipt_outbox (status, created_at, attempt_id)`,
		},
	},
	{
		version: 2,
		statements: []string{
			`ALTER TABLE receipt_outbox ADD COLUMN error_code TEXT NOT NULL DEFAULT ''`,
		},
	},
	{
		// v3 adds the remaining v3 receipt bindings needed to rebuild a signed
		// result frame for reconnect replay. Raw task inputs and model outputs
		// are still never persisted (MA05); process-local frames hold the
		// marshaled result body only while the agent is alive.
		version: 3,
		statements: []string{
			`ALTER TABLE receipt_outbox ADD COLUMN node_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE receipt_outbox ADD COLUMN nonce TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE receipt_outbox ADD COLUMN issued_at TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE receipt_outbox ADD COLUMN backend TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE receipt_outbox ADD COLUMN latency_ms INTEGER NOT NULL DEFAULT 0`,
		},
	},
}

// Open creates or opens the database at path, applies pending migrations and
// verifies that the file is intact. An error means the agent must not serve
// tasks: a corrupt or unreadable state is a fail-closed condition.
func Open(ctx context.Context, path string) (*Store, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("%w: empty local state path", ErrInvalid)
	}
	if err := ensureParentDir(path); err != nil {
		return nil, err
	}
	if err := checkSQLiteHeader(path); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, classify(err)
	}
	// One writer keeps SQLite's locking model trivial and matches the
	// single-agent process.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	store := &Store{db: db, path: path, frames: make(map[string][]byte)}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, classify(err)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout = 5000"); err != nil {
		db.Close()
		return nil, classify(err)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		db.Close()
		return nil, classify(err)
	}
	if err := store.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	if err := store.integrityCheck(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return store, nil
}

// Close releases the database. It is safe to call more than once.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Path returns the database location.
func (s *Store) Path() string { return s.path }

// Degraded reports whether a write failed with a fatal storage condition
// (disk full or corruption) and the store paused further writes.
func (s *Store) Degraded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.degraded
}

// SchemaVersion reports the PRAGMA user_version currently stored on disk.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, classify(err)
	}
	return version, nil
}

// Check re-runs SQLite's quick_check. Startup calls the same check.
func (s *Store) Check(ctx context.Context) error {
	return s.integrityCheck(ctx)
}

func (s *Store) integrityCheck(ctx context.Context) error {
	var result string
	if err := s.db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return classify(err)
	}
	if strings.ToLower(strings.TrimSpace(result)) != "ok" {
		return fmt.Errorf("%w: %s", ErrCorrupt, result)
	}
	return nil
}

func (s *Store) migrate(ctx context.Context) error {
	current, err := s.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	if current > SchemaVersion {
		return fmt.Errorf("%w: found %d, this agent supports %d", ErrNewerSchema, current, SchemaVersion)
	}
	for _, m := range migrations {
		if m.version <= current {
			continue
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return classify(err)
		}
		for _, statement := range m.statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				tx.Rollback()
				return classify(err)
			}
		}
		// PRAGMA user_version cannot take a bound parameter.
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", m.version)); err != nil {
			tx.Rollback()
			return classify(err)
		}
		if err := tx.Commit(); err != nil {
			return classify(err)
		}
	}
	return nil
}

// write runs fn in a transaction and pauses the store on a fatal storage
// failure so the caller stops taking work instead of retrying forever.
func (s *Store) write(ctx context.Context, fn func(*sql.Tx) error) error {
	s.mu.Lock()
	degraded := s.degraded
	s.mu.Unlock()
	if degraded {
		return fmt.Errorf("%w: an earlier write failed", ErrUnavailable)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return s.fail(err)
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return s.fail(err)
	}
	if err := tx.Commit(); err != nil {
		return s.fail(err)
	}
	return nil
}

func (s *Store) fail(err error) error {
	if err == nil {
		return nil
	}
	classified := classify(err)
	if errors.Is(classified, ErrDiskFull) || errors.Is(classified, ErrCorrupt) {
		s.mu.Lock()
		s.degraded = true
		s.mu.Unlock()
		return fmt.Errorf("%w: %w", ErrUnavailable, classified)
	}
	return classified
}

// classify maps driver errors to the sentinels callers switch on.
func classify(err error) error {
	if err == nil {
		return nil
	}
	for _, known := range []error{ErrInvalid, ErrCorrupt, ErrDiskFull, ErrUnavailable, ErrNewerSchema, ErrDuplicateReceipt, ErrReceiptNotFound} {
		if errors.Is(err, known) {
			return err
		}
	}

	var coder interface{ Code() int }
	if errors.As(err, &coder) && coder.Code() == 13 { // SQLITE_FULL
		return fmt.Errorf("%w: %v", ErrDiskFull, err)
	}

	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "database or disk is full"):
		return fmt.Errorf("%w: %v", ErrDiskFull, err)
	case strings.Contains(message, "not a database"),
		strings.Contains(message, "malformed"),
		strings.Contains(message, "file is encrypted"):
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	return err
}

func ensureParentDir(path string) error {
	dir := filepath.Dir(path)
	if dir == "" || dir == "." {
		return nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create local state directory %s: %w", dir, err)
	}
	return nil
}

// checkSQLiteHeader rejects a file that exists but is not SQLite before the
// driver tries to read a schema from it, so corruption is reported as
// ErrCorrupt rather than an opaque driver panic or panic-like error.
func checkSQLiteHeader(path string) error {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open local state %s: %w", path, err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat local state %s: %w", path, err)
	}
	if info.IsDir() {
		return fmt.Errorf("local state path %s is a directory", path)
	}
	if info.Size() == 0 {
		return nil
	}

	header := make([]byte, len(sqliteHeader))
	if _, err := io.ReadFull(file, header); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrCorrupt, path, err)
	}
	if string(header) != sqliteHeader {
		return fmt.Errorf("%w: %s: bad file header", ErrCorrupt, path)
	}
	return nil
}

func nowMillis() int64 { return time.Now().UTC().UnixMilli() }

func fromMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
