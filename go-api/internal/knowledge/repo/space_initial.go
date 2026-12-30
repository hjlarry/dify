package repo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func stageInitialSource(ctx context.Context, q *sqlc.Queries, c domain.SpaceCreation, v domain.SpaceCreated) error {
	if c.Initial == nil {
		return nil
	}
	if v.State != "provisioning" && v.State != "active" {
		return domain.ErrProductConflict
	}
	payload, err := json.Marshal(c.Initial)
	if err != nil {
		return domain.ErrProductRequest
	}
	digest := sha256.Sum256(payload)
	n, err := q.StageInitialSource(ctx, sqlc.StageInitialSourceParams{Tenant: c.Request.Tenant, Control: v.Control, Actor: c.Owner, Command: v.OperationID, Payload: payload, Digest: hex.EncodeToString(digest[:])})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrProductConflict
	}
	return nil
}

func (s *Store) ClaimInitialSource(ctx context.Context, leaseSeconds int) (*domain.InitialSource, error) {
	if leaseSeconds < 1 || leaseSeconds > 600 {
		return nil, domain.ErrProductRequest
	}
	receipt := uuid.NewString()
	r, err := sqlc.New(s.Pool).ClaimInitialSource(ctx, sqlc.ClaimInitialSourceParams{Receipt: receipt, LeaseSeconds: int32(leaseSeconds)})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	job := &domain.InitialSource{Tenant: r.Tenant, Control: r.Control, Command: r.Command, Account: r.Actor, Receipt: receipt, Attempt: int(r.Attempts), SpaceState: r.SpaceState, Workflow: r.WorkflowID}
	dec := json.NewDecoder(bytes.NewReader(r.Payload))
	dec.UseNumber()
	if dec.Decode(&job.Payload) != nil {
		job.Payload = nil
	}
	return job, nil
}

func (s *Store) SettleInitialSource(ctx context.Context, j domain.InitialSource, outcome domain.InitialOutcome) error {
	switch outcome {
	case domain.SourcePending:
		// Same initial attempt and 180 retries as the 1.21.1 task.
		if j.Attempt >= 181 {
			outcome = domain.SourceFailed
		}
	case domain.SourceImported:
		if j.Workflow == "" {
			return domain.ErrProductRequest
		}
	case domain.SourceFailed:
	default:
		return domain.ErrProductRequest
	}
	n, err := sqlc.New(s.Pool).SettleInitialSource(ctx, sqlc.SettleInitialSourceParams{Tenant: j.Tenant, Command: j.Command, Receipt: j.Receipt, Workflow: j.Workflow, Outcome: string(outcome)})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrLifecycleLease
	}
	return nil
}
