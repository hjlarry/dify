package repo

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) CreateSpace(ctx context.Context, actor domain.Scope, c domain.SpaceCreation) (domain.SpaceCreated, error) {
	var result domain.SpaceCreated
	tenant, owner := actor.Tenant, actor.Account
	if actor.Service() || actor.OpenAPI {
		return result, domain.ErrProductAccess
	}
	if err := c.Prepare(tenant, owner); err != nil {
		return result, err
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockKnowledgeWorkspace(ctx, tenant); err != nil {
			return missing(err, domain.ErrProductAccess)
		}
		if _, err := q.ActiveSpaceCutover(ctx, tenant); err != nil {
			return missing(err, domain.ErrProductOperation)
		}
		role, err := q.CheckSpaceCreator(ctx, sqlc.CheckSpaceCreatorParams{Tenant: tenant, Actor: owner})
		if err != nil {
			return missing(err, domain.ErrProductAccess)
		}
		if !actor.RBAC && !slices.Contains([]string{"owner", "admin", "editor", "dataset_operator"}, role) {
			return domain.ErrProductAccess
		}
		r := c.Request
		existing, err := q.PriorSpaceCreation(ctx, sqlc.PriorSpaceCreationParams{Tenant: tenant, Provision: r.ProvisioningKey, Key: r.IdempotencyKey, Command: r.OperationID})
		if err == nil {
			if existing.Owner != owner {
				return domain.ErrProductConflict
			}
			result, err = c.Result(existing.Control, existing.State, existing.Payload)
			if err != nil {
				return err
			}
			return stageInitialSource(ctx, q, c, result)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		n, err := q.CheckSpaceMembers(ctx, sqlc.CheckSpaceMembersParams{Tenant: tenant, Members: c.Members})
		if err != nil {
			return err
		}
		if n != int64(len(c.Members)) {
			return domain.ErrProductRequest
		}
		if err := q.InsertProductSpace(ctx, sqlc.InsertProductSpaceParams{Tenant: tenant, Control: r.Control, Actor: owner, Provision: r.ProvisioningKey, Command: r.OperationID, Visibility: c.Visibility}); err != nil {
			return err
		}
		if err := q.InitializeSpaceGrants(ctx, sqlc.InitializeSpaceGrantsParams{Tenant: tenant, Control: r.Control, Actor: owner, Accounts: append([]string{owner}, c.Members...)}); err != nil {
			return err
		}
		if err := q.SaveSpaceExternalPolicy(ctx, sqlc.SaveSpaceExternalPolicyParams{Tenant: tenant, Control: r.Control, Service: true, Agent: true, Workflow: true, Personal: true, Actor: owner}); err != nil {
			return err
		}
		payload, err := c.Payload()
		if err != nil {
			return err
		}
		if err = q.QueueSpaceProvision(ctx, sqlc.QueueSpaceProvisionParams{Tenant: tenant, Control: r.Control, Command: r.OperationID, Key: r.IdempotencyKey, Payload: payload}); err != nil {
			return err
		}
		result, err = c.Result(r.Control, "provisioning", payload)
		if err != nil {
			return err
		}
		return stageInitialSource(ctx, q, c, result)
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return domain.SpaceCreated{}, domain.ErrProductConflict
	}
	if err != nil {
		return domain.SpaceCreated{}, err
	}
	return result, nil
}
