package repo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s Store) QueueInvestigations(ctx context.Context, jobs []domain.InvestigationJob) error {
	if len(jobs) == 0 {
		return nil
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		for _, job := range jobs {
			c := job.Context
			validOwner := c.Valid()
			if job.Child != "" {
				validOwner = uuid.Validate(job.Child) == nil && c.Owner("").Principal().Valid() && uuid.Validate(c.Conversation) == nil
			}
			if !job.Report.Valid(job.Control) || c.Temporary != nil || !validOwner {
				return knowledge.ErrInvalidReport
			}
			data, err := json.Marshal(job)
			if err != nil || len(data) > 5<<20 {
				return knowledge.ErrInvalidReport
			}
			sum := sha256.Sum256(data)
			n, err := q.QueueAgentInvestigation(ctx, sqlc.QueueAgentInvestigationParams{Tenant: c.Tenant, App: c.App, Report: job.Report.ID, Payload: data, Digest: sum[:]})
			if err != nil {
				return err
			}
			if n != 1 {
				return knowledge.ErrInvalidReport
			}
		}
		return nil
	})
}

type InvestigationLease struct {
	Job                        domain.InvestigationJob
	tenant, app, report, lease string
	Attempt                    int32
}

func (s Store) ClaimInvestigation(ctx context.Context) (*InvestigationLease, error) {
	lease := uuid.NewString()
	row, err := sqlc.New(s.Pool).ClaimAgentInvestigation(ctx, lease)
	if err != nil {
		return nil, noRow(err, nil)
	}
	claim := &InvestigationLease{tenant: row.Tenant, app: row.App, report: row.Report, lease: lease, Attempt: row.Attempt}
	sum := sha256.Sum256(row.Payload)
	j := &claim.Job
	if !bytes.Equal(sum[:], row.Digest) || json.Unmarshal(row.Payload, j) != nil || j.Context.Tenant != row.Tenant || j.Context.App != row.App || j.Report.ID != row.Report || !j.Report.Valid(j.Control) {
		return nil, errors.Join(knowledge.ErrInvalidReport, s.SettleInvestigation(ctx, claim, "rejected"))
	}
	return claim, nil
}

var ErrInvestigationLease = errors.New("investigation delivery lease lost")

func (s Store) SettleInvestigation(ctx context.Context, c *InvestigationLease, outcome string) error {
	if c == nil || c.Attempt < 1 {
		return ErrInvestigationLease
	}
	var delay int32
	switch outcome {
	case "ready":
		if c.Attempt >= 4 {
			outcome = "failed"
		} else {
			delay = 30 << (c.Attempt - 1)
		}
	case "sent", "rejected", "failed":
	default:
		return knowledge.ErrInvalidReport
	}
	n, err := sqlc.New(s.Pool).SettleAgentInvestigation(ctx, sqlc.SettleAgentInvestigationParams{
		Tenant: c.tenant, App: c.app, Report: c.report, Lease: c.lease, Outcome: outcome, DelaySeconds: delay})
	if err == nil && n != 1 {
		return ErrInvestigationLease
	}
	return err
}
