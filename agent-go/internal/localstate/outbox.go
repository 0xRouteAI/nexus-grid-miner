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
// an acked receipt is terminal evidence and is never sent again.
const (
	ReceiptPending = "pending"
	ReceiptAcked   = "acked"
)

// Receipt is one outbox entry for a task attempt. It deliberately holds only
// identifiers, digests and the signature: no raw input, no raw output and no
// key material are persisted.
type Receipt struct {
	AttemptID    string    `json:"attempt_id"`
	TaskID       string    `json:"task_id"`
	ModelSlug    string    `json:"model_slug,omitempty"`
	ModelVersion string    `json:"model_version,omitempty"`
	InputDigest  string    `json:"input_digest,omitempty"`
	OutputDigest string    `json:"output_digest,omitempty"`
	Signature    string    `json:"signature,omitempty"`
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
				 output_digest, signature, error_code, status, created_at, acked_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)
			ON CONFLICT (attempt_id) DO NOTHING`,
			receipt.AttemptID, receipt.TaskID, receipt.ModelSlug, receipt.ModelVersion,
			receipt.InputDigest, receipt.OutputDigest, receipt.Signature, receipt.ErrorCode,
			ReceiptPending, receipt.CreatedAt.UTC().UnixMilli(),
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

	return s.write(ctx, func(tx *sql.Tx) error {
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
}

// Receipt returns one outbox entry.
func (s *Store) Receipt(ctx context.Context, attemptID string) (Receipt, bool, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT attempt_id, task_id, model_slug, model_version, input_digest,
		       output_digest, signature, error_code, status, created_at, acked_at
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
// <= 0 returns every pending receipt.
func (s *Store) PendingReceipts(ctx context.Context, limit int) ([]Receipt, error) {
	query := `
		SELECT attempt_id, task_id, model_slug, model_version, input_digest,
		       output_digest, signature, error_code, status, created_at, acked_at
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

func scanReceipt(row rowScanner) (Receipt, error) {
	var (
		receipt   Receipt
		createdAt int64
		ackedAt   int64
	)
	if err := row.Scan(
		&receipt.AttemptID, &receipt.TaskID, &receipt.ModelSlug, &receipt.ModelVersion,
		&receipt.InputDigest, &receipt.OutputDigest, &receipt.Signature,
		&receipt.ErrorCode, &receipt.Status, &createdAt, &ackedAt,
	); err != nil {
		return Receipt{}, err
	}
	receipt.CreatedAt = fromMillis(createdAt)
	receipt.AckedAt = fromMillis(ackedAt)
	return receipt, nil
}
