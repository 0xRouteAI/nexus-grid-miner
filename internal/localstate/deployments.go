package localstate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Deployment statuses describe what the agent intends and observes locally.
const (
	DeploymentDesired = "desired"
	DeploymentRunning = "running"
	DeploymentStopped = "stopped"
	DeploymentFailed  = "failed"
)

// Deployment is the persisted expectation and last known state for one model
// on one node. It carries digests only; model files and weights live in the
// runtime cache, not in this database.
type Deployment struct {
	NodeID        string    `json:"node_id"`
	ModelSlug     string    `json:"model_slug"`
	ModelVersion  string    `json:"model_version"`
	ImageDigest   string    `json:"image_digest,omitempty"`
	WeightsDigest string    `json:"weights_digest,omitempty"`
	Status        string    `json:"status"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// SaveDeployment inserts or replaces the record for (NodeID, ModelSlug).
func (s *Store) SaveDeployment(ctx context.Context, deployment Deployment) error {
	if err := deployment.validate(); err != nil {
		return err
	}
	if deployment.UpdatedAt.IsZero() {
		deployment.UpdatedAt = fromMillis(nowMillis())
	}

	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO deployments
				(node_id, model_slug, model_version, image_digest, weights_digest, status, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (node_id, model_slug) DO UPDATE SET
				model_version  = excluded.model_version,
				image_digest   = excluded.image_digest,
				weights_digest = excluded.weights_digest,
				status         = excluded.status,
				updated_at     = excluded.updated_at`,
			deployment.NodeID, deployment.ModelSlug, deployment.ModelVersion,
			deployment.ImageDigest, deployment.WeightsDigest,
			deployment.Status, deployment.UpdatedAt.UTC().UnixMilli(),
		)
		return err
	})
}

// Deployment returns the record for (nodeID, modelSlug); ok is false when the
// pair has never been recorded.
func (s *Store) Deployment(ctx context.Context, nodeID, modelSlug string) (Deployment, bool, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT node_id, model_slug, model_version, image_digest, weights_digest, status, updated_at
		FROM deployments WHERE node_id = ? AND model_slug = ?`, nodeID, modelSlug)

	deployment, err := scanDeployment(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Deployment{}, false, nil
	}
	if err != nil {
		return Deployment{}, false, classify(err)
	}
	return deployment, true, nil
}

// Deployments lists every persisted deployment ordered by node and model.
func (s *Store) Deployments(ctx context.Context) ([]Deployment, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT node_id, model_slug, model_version, image_digest, weights_digest, status, updated_at
		FROM deployments ORDER BY node_id, model_slug`)
	if err != nil {
		return nil, classify(err)
	}
	defer rows.Close()

	var deployments []Deployment
	for rows.Next() {
		deployment, err := scanDeployment(rows)
		if err != nil {
			return nil, classify(err)
		}
		deployments = append(deployments, deployment)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}
	return deployments, nil
}

func (d Deployment) validate() error {
	switch {
	case strings.TrimSpace(d.NodeID) == "":
		return fmt.Errorf("%w: deployment node_id is empty", ErrInvalid)
	case strings.TrimSpace(d.ModelSlug) == "":
		return fmt.Errorf("%w: deployment model_slug is empty", ErrInvalid)
	case strings.TrimSpace(d.ModelVersion) == "":
		return fmt.Errorf("%w: deployment model_version is empty", ErrInvalid)
	}
	switch d.Status {
	case DeploymentDesired, DeploymentRunning, DeploymentStopped, DeploymentFailed:
		return nil
	default:
		return fmt.Errorf("%w: deployment status %q", ErrInvalid, d.Status)
	}
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanDeployment(row rowScanner) (Deployment, error) {
	var (
		deployment Deployment
		updatedAt  int64
	)
	if err := row.Scan(
		&deployment.NodeID, &deployment.ModelSlug, &deployment.ModelVersion,
		&deployment.ImageDigest, &deployment.WeightsDigest,
		&deployment.Status, &updatedAt,
	); err != nil {
		return Deployment{}, err
	}
	deployment.UpdatedAt = fromMillis(updatedAt)
	return deployment, nil
}
