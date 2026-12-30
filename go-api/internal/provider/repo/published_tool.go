package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func publishedTool(p sqlc.WorkflowToolCatalogRow) domain.StoredProvider {
	return domain.StoredProvider{ID: p.ID, Author: p.Author, Name: p.Name, Label: p.Label, Description: p.Description, Icon: p.Icon, Labels: p.Labels,
		Workflow: domain.WorkflowTool{App: p.AppID, Parameters: p.ParameterConfiguration, Graph: p.Graph, Features: p.Features, Privacy: p.Privacy, Version: p.Version, Synced: p.Synced}}
}

func (s *Store) PublishedTool(ctx context.Context, tenant, tool, app string) (domain.StoredProvider, error) {
	if uuid.Validate(tenant) != nil || (tool == "") == (app == "") || tool != "" && uuid.Validate(tool) != nil || app != "" && uuid.Validate(app) != nil {
		return domain.StoredProvider{}, domain.ErrMissing
	}
	rows, err := sqlc.New(s.Pool).WorkflowToolCatalog(ctx, sqlc.WorkflowToolCatalogParams{Tenant: tenant, Tool: tool, App: app})
	if err != nil {
		return domain.StoredProvider{}, err
	}
	if len(rows) != 1 {
		return domain.StoredProvider{}, domain.ErrMissing
	}
	return publishedTool(rows[0]), nil
}

func replaceToolLabels(ctx context.Context, q *sqlc.Queries, kind, key string, labels []string) error {
	if err := q.ClearStoredToolLabels(ctx, sqlc.ClearStoredToolLabelsParams{Tool: key, Kind: kind}); err != nil {
		return err
	}
	if len(labels) == 0 {
		return nil
	}
	return q.BindStoredToolLabels(ctx, sqlc.BindStoredToolLabelsParams{Tool: key, Kind: kind, Labels: labels})
}

// PublishTool locks the same app row as publication before loading the graph.
// The schema check is local and runs on exactly the version being pinned.
func (s *Store) PublishTool(ctx context.Context, sc domain.Scope, r domain.StoredProvider, check func(domain.StoredProvider) error) (string, error) {
	key, app := r.ID, r.Workflow.App
	createID := r.Workflow.ImportID
	if createID != "" && (key != "" || uuid.Validate(createID) != nil) {
		return "", domain.ErrInvalid
	}
	if uuid.Validate(sc.Account) != nil || (key == "") == (app == "") || key != "" && uuid.Validate(key) != nil || app != "" && uuid.Validate(app) != nil || check == nil {
		return "", domain.ErrInvalid
	}
	err := s.write(ctx, sc, func(q *sqlc.Queries) error {
		target, err := q.LockToolPublication(ctx, sqlc.LockToolPublicationParams{Tenant: sc.Tenant, App: app, Tool: key})
		if errors.Is(err, pgx.ErrNoRows) && key != "" {
			return domain.ErrMissing
		}
		if errors.Is(err, pgx.ErrNoRows) || err == nil && target.WorkflowID == "" {
			return domain.ErrInvalid
		}
		if err != nil {
			return err
		}
		flow, err := q.ToolPublicationGraph(ctx, sqlc.ToolPublicationGraphParams{Tenant: sc.Tenant, App: target.AppID, Workflow: target.WorkflowID})
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrInvalid
		}
		if err != nil {
			return err
		}
		r.Workflow.App, r.Workflow.Graph, r.Workflow.Features, r.Workflow.Version = target.AppID, flow.Graph, flow.Features, flow.Version
		if err = check(r); err != nil {
			return err
		}
		if key == "" {
			if createID == "" {
				createID = uuid.NewString()
			}
			key, err = q.PublishWorkflowTool(ctx, sqlc.PublishWorkflowToolParams{Tool: createID, Tenant: sc.Tenant, Actor: sc.Account, App: target.AppID, Name: r.Name, Label: r.Label, Icon: r.Icon, Description: r.Description, Parameters: r.Workflow.Parameters, Privacy: r.Workflow.Privacy, Version: flow.Version})
		} else {
			var n int64
			n, err = q.ReplaceWorkflowTool(ctx, sqlc.ReplaceWorkflowToolParams{Tenant: sc.Tenant, App: target.AppID, Tool: key, Name: r.Name, Label: r.Label, Icon: r.Icon, Description: r.Description, Parameters: r.Workflow.Parameters, Privacy: r.Workflow.Privacy, Version: flow.Version})
			if err == nil && n == 0 {
				return domain.ErrMissing
			}
		}
		if err != nil {
			return err
		}
		return replaceToolLabels(ctx, q, "workflow", key, r.Labels)
	})
	if err != nil {
		return "", storedToolError(err)
	}
	return key, nil
}
func storedToolError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && (pg.Code == "23505" || pg.Code == "22001") {
		return domain.ErrInvalid
	}
	return err
}

func (s *Store) UnpublishTool(ctx context.Context, sc domain.Scope, tool string) error {
	if uuid.Validate(tool) != nil {
		return domain.ErrMissing
	}
	return s.write(ctx, sc, func(q *sqlc.Queries) error {
		n, err := q.UnpublishWorkflowTool(ctx, sqlc.UnpublishWorkflowToolParams{Tenant: sc.Tenant, Tool: tool})
		if err != nil {
			return err
		}
		if n == 0 {
			return domain.ErrMissing
		}
		return replaceToolLabels(ctx, q, "workflow", tool, nil)
	})
}
