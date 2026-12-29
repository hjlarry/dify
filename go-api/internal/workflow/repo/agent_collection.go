package repo

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s Runs) QueueAgentCollection(ctx context.Context) (int64, error) {
	return sqlc.New(s.Pool).EnqueueRetiredAgentResources(ctx)
}

// Read under short locks and repeat the same check after the remote calls.
// Never keep a database connection open while destroying backend resources.
func retiredWorkspace(ctx context.Context, q *sqlc.Queries, tenant, id string) (string, []domain.RetiredBinding, error) {
	row, err := q.AgentCollectionWorkspace(ctx, sqlc.AgentCollectionWorkspaceParams{Tenant: tenant, ResourceID: id})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", nil, err
	}
	bindings, err := q.AgentCollectionBindings(ctx, sqlc.AgentCollectionBindingsParams{Tenant: tenant, ResourceID: id})
	if err != nil {
		return "", nil, err
	}
	var ref string
	if row.Status == "retired" {
		if len(bindings) == 0 || row.BackendWorkspaceRef == "" {
			return "", nil, domain.ErrAgentBinding
		}
		ref = row.BackendWorkspaceRef
	}
	var retired []domain.RetiredBinding
	for _, b := range bindings {
		if b.Status != "retired" {
			if ref != "" {
				return "", nil, domain.ErrAgentBinding
			}
			continue
		}
		if b.BackendBindingRef == "" {
			return "", nil, domain.ErrAgentBinding
		}
		retired = append(retired, domain.RetiredBinding{ID: b.BindingID, Ref: b.BackendBindingRef})
	}
	return ref, retired, nil
}

func (s Runs) ClaimAgentCollection(ctx context.Context) (domain.RetiredResources, bool, error) {
	token := uuid.NewString()
	q := sqlc.New(s.Pool)
	row, err := q.LeaseAgentResource(ctx, token)
	if err != nil {
		return domain.RetiredResources{}, false, noRow(err, nil)
	}
	job := domain.RetiredResources{Tenant: row.Tenant, Kind: row.Kind, ID: row.ResourceID, Token: token}
	switch job.Kind {
	case "workspace":
		err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
			var loadErr error
			job.Workspace, job.Bindings, loadErr = retiredWorkspace(ctx, sqlc.New(tx), job.Tenant, job.ID)
			return loadErr
		})
	case "home":
		job.Home, err = q.RetiredAgentHome(ctx, sqlc.RetiredAgentHomeParams{Tenant: job.Tenant, ResourceID: job.ID})
		if err == nil && job.Home == "" {
			err = domain.ErrAgentBinding
		}
		err = noRow(err, nil)
	default:
		err = domain.ErrAgentBinding
	}
	return job, true, err
}

func (s Runs) FinishAgentCollection(ctx context.Context, job domain.RetiredResources) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := expectOne(q.FinishAgentResource(ctx, sqlc.FinishAgentResourceParams{Tenant: job.Tenant, Kind: job.Kind, ResourceID: job.ID, Token: job.Token})); err != nil {
			return err
		}
		if job.Kind == "home" {
			if job.Home == "" {
				return nil
			}
			return expectOne(q.ForgetRetiredAgentHome(ctx, sqlc.ForgetRetiredAgentHomeParams{Tenant: job.Tenant, ResourceID: job.ID, Ref: job.Home}))
		}
		ref, bindings, err := retiredWorkspace(ctx, q, job.Tenant, job.ID)
		if err != nil {
			return err
		}
		if ref != job.Workspace || !slices.Equal(bindings, job.Bindings) {
			return domain.ErrRunConflict
		}
		n, err := q.ForgetRetiredBindings(ctx, sqlc.ForgetRetiredBindingsParams{Tenant: job.Tenant, ResourceID: job.ID})
		if err != nil {
			return err
		}
		if n != int64(len(bindings)) {
			return domain.ErrRunConflict
		}
		if ref == "" {
			return nil
		}
		return expectOne(q.ForgetRetiredWorkspace(ctx, sqlc.ForgetRetiredWorkspaceParams{Tenant: job.Tenant, ResourceID: job.ID, Ref: ref}))
	})
}
