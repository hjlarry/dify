package repo

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

const retryUpgradePrefix = "go:retry:"

func (s *Store) ClaimUpgrade(ctx context.Context) (*domain.UpgradeStep, error) {
	var j domain.UpgradeStep
	j.Receipt = uuid.NewString()
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.ClaimUpgrade(ctx, j.Receipt)
		if err != nil {
			return err
		}
		j.Job, j.Tenant, j.Dataset, j.Owner = row.Job, row.Tenant, row.Dataset, row.Owner
		j.Stage, j.Control, j.SpaceState = row.Stage, row.Control, row.SpaceState
		if count, ok := strings.CutPrefix(row.Prior, retryUpgradePrefix); ok {
			j.Retries, _ = strconv.Atoi(count)
		}
		j.TotalSources, j.CompletedSources = row.TotalSources, row.CompletedSources
		j.TotalDocuments, j.CompletedDocuments = row.TotalDocuments, row.CompletedDocuments
		j.Config, j.Profile, j.Permissions = upgradeObject(row.ConfigSnapshot), upgradeObject(row.ResolvedConfiguration), upgradeObject(row.PermissionSnapshot)
		if err = json.Unmarshal(row.AppBindingSnapshot, &j.Bindings); err != nil {
			return err
		}
		if err = json.Unmarshal(row.TagIdsSnapshot, &j.Tags); err != nil {
			return err
		}
		if j.Stage == "validating" && len(j.Profile) == 0 {
			j.Defaults, err = upgradeDefaults(ctx, q, j.Tenant)
			if err != nil {
				return err
			}
		}
		return q.RenewUpgradeFiles(ctx, j.Job)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func (s *Store) SettleUpgrade(ctx context.Context, j domain.UpgradeStep, out domain.UpgradeOutcome) error {
	if out.Pending && j.Retries >= 360 {
		out = domain.UpgradeOutcome{Failure: "KnowledgeFSUpgradeNotReadyError", Reason: "KnowledgeFS upgrade checkpoint is still pending"}
	}
	p := sqlc.FinishUpgradeStepParams{Job: j.Job, Tenant: j.Tenant, Receipt: j.Receipt, Stage: j.Stage, NextStage: j.Stage, Outcome: "queued", Control: out.Control}
	if out.Profile != nil {
		profile, err := json.Marshal(out.Profile)
		if err != nil {
			return err
		}
		p.Profile = profile
	}
	if out.Next != "" {
		p.NextStage = out.Next
	}
	switch {
	case out.Failure != "":
		p.Outcome, p.Failure, p.Reason = "failed", out.Failure, out.Reason
	case out.Pending:
		p.Retry = retryUpgradePrefix + strconv.Itoa(j.Retries+1)
	case out.Next == "completed" && j.Stage == "finalizing":
		p.Outcome = "succeeded"
	}
	n, err := sqlc.New(s.Pool).FinishUpgradeStep(ctx, p)
	if err == nil && n == 0 {
		return domain.ErrLifecycleLease
	}
	return err
}
