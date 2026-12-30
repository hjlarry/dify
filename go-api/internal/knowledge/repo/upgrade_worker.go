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
		if j.Stage == "creating_sources" {
			if err = startUpgradeSource(ctx, q, &j); err != nil {
				return err
			}
		}
		if j.Stage == "submitting_documents" {
			doc, err := q.StartUpgradeDocument(ctx, sqlc.StartUpgradeDocumentParams{Job: j.Job, Tenant: j.Tenant})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			j.Item, j.File, j.Staged = doc.ID, doc.UploadID, doc.StagedID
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
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := upgradeChanged(q.FinishUpgradeStep(ctx, p)); err != nil {
			return err
		}
		if j.Item == "" || p.Retry != "" {
			return nil
		}
		if j.Stage == "creating_sources" {
			if p.Failure != "" {
				return upgradeChanged(q.FailUpgradeSource(ctx, sqlc.FailUpgradeSourceParams{Job: j.Job, Item: j.Item, Code: p.Failure, Message: p.Reason}))
			}
			return upgradeChanged(q.CompleteUpgradeSource(ctx, sqlc.CompleteUpgradeSourceParams{Job: j.Job, Item: j.Item,
				ConnectionID: out.Connection, SourceID: out.Source, Workflow: out.Workflow, Warning: out.Warning}))
		}
		if j.Stage == "submitting_documents" {
			if p.Failure != "" {
				return upgradeChanged(q.FailUpgradeDocument(ctx, sqlc.FailUpgradeDocumentParams{Job: j.Job, Item: j.Item, Code: p.Failure, Message: p.Reason}))
			}
			return upgradeChanged(q.CompleteUpgradeDocument(ctx, sqlc.CompleteUpgradeDocumentParams{Job: j.Job, Item: j.Item,
				Asset: out.Asset, Logical: out.Document, Compilation: out.Compilation}))
		}
		return domain.ErrLifecycleLease
	})
}

func upgradeChanged(n int64, err error) error {
	if err == nil && n != 1 {
		return domain.ErrLifecycleLease
	}
	return err
}

func startUpgradeSource(ctx context.Context, q *sqlc.Queries, j *domain.UpgradeStep) error {
	row, err := q.StartUpgradeSource(ctx, sqlc.StartUpgradeSourceParams{Job: j.Job, Tenant: j.Tenant})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	j.Item, j.Source = row.ID, upgradeObject(row.PayloadSnapshot)
	if j.Source["kind"] == "online_document" {
		id, err := q.UpgradeNotionCredential(ctx, sqlc.UpgradeNotionCredentialParams{Tenant: j.Tenant, Legacy: domain.Text(j.Source["legacy_credential_id"]), WorkspaceID: domain.Text(j.Source["legacy_workspace_id"])})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		j.Source["credential_id"] = id
	}
	delete(j.Source, "legacy_credential_id")
	delete(j.Source, "legacy_workspace_id")
	return nil
}

func (s *Store) RememberUpgradeStage(ctx context.Context, j domain.UpgradeStep, id string) error {
	return upgradeChanged(sqlc.New(s.Pool).RememberUpgradeStage(ctx, sqlc.RememberUpgradeStageParams{
		Tenant: j.Tenant, Job: j.Job, Item: j.Item, Receipt: j.Receipt, Upload: id}))
}
