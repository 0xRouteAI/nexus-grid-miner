package localstate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Receipt statuses. A pending receipt has not been acknowledged by the server;
// acked and rejected are terminal and are never sent again.
const (
	ReceiptPending  = "pending"
	ReceiptAcked    = "acked"
	ReceiptRejected = "rejected"
)

// Receipt is one outbox entry for a task attempt. It deliberately holds only
// identifiers, digests and the signature: no raw input, no raw output and no
// key material are persisted in SQLite. Process-local frames (RememberFrame)
// may hold the marshaled result for reconnect replay within the same process.
type Receipt struct {
	AttemptID    string    `json:"attempt_id"`
	TaskID       string    `json:"task_id"`
	ModelSlug    string    `json:"model_slug,omitempty"`
	ModelVersion string    `json:"model_version,omitempty"`
	Backend      string    `json:"backend,omitempty"`
	NodeID       string    `json:"node_id,omitempty"`
	InputDigest  string    `json:"input_digest,omitempty"`
	OutputDigest string    `json:"output_digest,omitempty"`
	Nonce        string    `json:"nonce,omitempty"`
	IssuedAt     string    `json:"issued_at,omitempty"`
	Signature    string    `json:"signature,omitempty"`
	LatencyMS    uint64    `json:"latency_ms,omitempty"`
	ErrorCode    string    `json:"error_code,omitempty"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
	AckedAt      time.Time `json:"acked_at,omitzero"`
}

// EnqueueReceipt records a pending receipt. Enqueueing the same attempt twice
// returns ErrDuplicateReceipt without touching the existing row, so a restart
// cannot double-execute or overwrite evidence.
func (s *Store) EnqueueReceipt(ctx context.Context, receipt Receipt) error {
	if strings.TrimSpace(receipt.AttemptID) == "" {
		return fmt.Errorf("%w: receipt attempt_id is empty", ErrInvalid)
	}
	if strings.TrimSpace(receipt.TaskID) == "" {
		return fmt.Errorf("%w: receipt task_id is empty", ErrInvalid)
	}
	if receipt.Status != "" && receipt.Status != ReceiptPending {
		return fmt.Errorf("%w: new receipt status %q; only %q can be enqueued", ErrInvalid, receipt.Status, ReceiptPending)
	}
	if receipt.CreatedAt.IsZero() {
		receipt.CreatedAt = fromMillis(nowMillis())
	}

	return s.write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `
			INSERT INTO receipt_outbox
				(attempt_id, task_id, model_slug, model_version, input_digest,
				 output_digest, signature, error_code, status, created_at, acked_at,
				 node_id, nonce, issued_at, backend, latency_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?)
			ON CONFLICT (attempt_id) DO NOTHING`,
			receipt.AttemptID, receipt.TaskID, receipt.ModelSlug, receipt.ModelVersion,
			receipt.InputDigest, receipt.OutputDigest, receipt.Signature, receipt.ErrorCode,
			ReceiptPending, receipt.CreatedAt.UTC().UnixMilli(),
			receipt.NodeID, receipt.Nonce, receipt.IssuedAt, receipt.Backend, int64(receipt.LatencyMS),
		)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return fmt.Errorf("%w: %s", ErrDuplicateReceipt, receipt.AttemptID)
		}
		return nil
	})
}

// AckReceipt marks a pending receipt as acknowledged. Acking an already acked
// receipt is a no-op so a duplicated ACK from the server is harmless.
func (s *Store) AckReceipt(ctx context.Context, attemptID string) error {
	if strings.TrimSpace(attemptID) == "" {
		return fmt.Errorf("%w: receipt attempt_id is empty", ErrInvalid)
	}

	err := s.write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `
			UPDATE receipt_outbox SET status = ?, acked_at = ?
			WHERE attempt_id = ? AND status = ?`,
			ReceiptAcked, nowMillis(), attemptID, ReceiptPending,
		)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected > 0 {
			return nil
		}

		var status string
		err = tx.QueryRowContext(ctx,
			`SELECT status FROM receipt_outbox WHERE attempt_id = ?`, attemptID,
		).Scan(&status)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("%w: %s", ErrReceiptNotFound, attemptID)
		case err != nil:
			return err
		case status == ReceiptAcked:
			return nil
		default:
			return fmt.Errorf("localstate: receipt %s has unexpected status %q", attemptID, status)
		}
	})
	if err == nil {
		s.ForgetFrame(attemptID)
	}
	return err
}

// RejectReceipt marks a pending receipt as permanently rejected after the
// server sent result_ack with accepted=false. Rejected attempts are terminal:
// they leave PendingReceipts and must not be replayed forever. Repeating the
// reject for an already rejected attempt is a no-op.
func (s *Store) RejectReceipt(ctx context.Context, attemptID, errorCode string) error {
	if strings.TrimSpace(attemptID) == "" {
		return fmt.Errorf("%w: receipt attempt_id is empty", ErrInvalid)
	}
	errorCode = strings.TrimSpace(errorCode)
	if errorCode == "" {
		errorCode = "rejected"
	}

	err := s.write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `
			UPDATE receipt_outbox SET status = ?, error_code = ?, acked_at = ?
			WHERE attempt_id = ? AND status = ?`,
			ReceiptRejected, errorCode, nowMillis(), attemptID, ReceiptPending,
		)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected > 0 {
			return nil
		}

		var status string
		err = tx.QueryRowContext(ctx,
			`SELECT status FROM receipt_outbox WHERE attempt_id = ?`, attemptID,
		).Scan(&status)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("%w: %s", ErrReceiptNotFound, attemptID)
		case err != nil:
			return err
		case status == ReceiptRejected || status == ReceiptAcked:
			// Terminal already: do not reopen for replay.
			return nil
		default:
			return fmt.Errorf("localstate: receipt %s has unexpected status %q", attemptID, status)
		}
	})
	if err == nil {
		s.ForgetFrame(attemptID)
	}
	return err
}

// Receipt returns one outbox entry.
func (s *Store) Receipt(ctx context.Context, attemptID string) (Receipt, bool, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT attempt_id, task_id, model_slug, model_version, input_digest,
		       output_digest, signature, error_code, status, created_at, acked_at,
		       node_id, nonce, issued_at, backend, latency_ms
		FROM receipt_outbox WHERE attempt_id = ?`, attemptID)

	receipt, err := scanReceipt(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, false, nil
	}
	if err != nil {
		return Receipt{}, false, classify(err)
	}
	return receipt, true, nil
}

// PendingReceipts returns unacknowledged receipts in execution order. limit
// <= 0 returns every pending receipt. Rejected and acked rows are excluded so
// permanent rejects never loop.
func (s *Store) PendingReceipts(ctx context.Context, limit int) ([]Receipt, error) {
	query := `
		SELECT attempt_id, task_id, model_slug, model_version, input_digest,
		       output_digest, signature, error_code, status, created_at, acked_at,
		       node_id, nonce, issued_at, backend, latency_ms
		FROM receipt_outbox WHERE status = ? ORDER BY created_at, attempt_id`
	args := []any{ReceiptPending}
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classify(err)
	}
	defer rows.Close()

	var receipts []Receipt
	for rows.Next() {
		receipt, err := scanReceipt(rows)
		if err != nil {
			return nil, classify(err)
		}
		receipts = append(receipts, receipt)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}
	return receipts, nil
}

// RememberFrame stores a marshaled ClientResult for reconnect replay. Frames
// live only in process memory; they are never written to SQLite.
func (s *Store) RememberFrame(attemptID string, frame []byte) {
	if s == nil || strings.TrimSpace(attemptID) == "" || len(frame) == 0 {
		return
	}
	copied := append([]byte(nil), frame...)
	s.mu.Lock()
	if s.frames == nil {
		s.frames = make(map[string][]byte)
	}
	s.frames[attemptID] = copied
	s.mu.Unlock()
}

// Frame returns a previously remembered marshaled ClientResult.
func (s *Store) Frame(attemptID string) ([]byte, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	frame, ok := s.frames[attemptID]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), frame...), true
}

// ForgetFrame drops a process-local frame after ACK or reject.
func (s *Store) ForgetFrame(attemptID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.frames, attemptID)
	s.mu.Unlock()
}

func scanReceipt(row rowScanner) (Receipt, error) {
	var (
		receipt   Receipt
		createdAt int64
		ackedAt   int64
		latency   int64
	)
	if err := row.Scan(
		&receipt.AttemptID, &receipt.TaskID, &receipt.ModelSlug, &receipt.ModelVersion,
		&receipt.InputDigest, &receipt.OutputDigest, &receipt.Signature,
		&receipt.ErrorCode, &receipt.Status, &createdAt, &ackedAt,
		&receipt.NodeID, &receipt.Nonce, &receipt.IssuedAt, &receipt.Backend, &latency,
	); err != nil {
		return Receipt{}, err
	}
	receipt.CreatedAt = fromMillis(createdAt)
	receipt.AckedAt = fromMillis(ackedAt)
	if latency > 0 {
		receipt.LatencyMS = uint64(latency)
	}
	return receipt, nil
}
