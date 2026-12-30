package repo

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func lifecycleTarget(ctx context.Context, q *sqlc.Queries, c domain.LifecycleCommand) (domain.LifecycleTarget, error) {
	r, err := q.SpaceLifecycleTarget(ctx, sqlc.SpaceLifecycleTargetParams{Tenant: c.Tenant, Control: c.Control})
	if err != nil {
		return domain.LifecycleTarget{}, err
	}
	return domain.LifecycleTarget{State: r.State, OperationID: r.LifecycleID, Remote: r.Remote, ProvisioningKey: r.ProvisioningKey,
		Revision: r.KnowledgeSpaceRevision, DeleteStatus: r.DeletionStatus, Unattempted: r.Untouched}, nil
}

// Never hold control-space locks across a network call. Use a new owner
// for every attempt, even if the same process picks up a lost lease.
func (s *Store) ClaimLifecycle(ctx context.Context, enabled bool, seconds int) (*domain.LifecycleCommand, error) {
	if seconds < 1 || seconds > 600 {
		return nil, domain.ErrProductOperation
	}
	worker := uuid.NewString()
	q := sqlc.New(s.Pool)
	r, err := q.ClaimSpaceLifecycle(ctx, sqlc.ClaimSpaceLifecycleParams{Enabled: enabled, Worker: worker, LeaseSeconds: int32(seconds)})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c := domain.LifecycleCommand{LifecycleBinding: domain.LifecycleBinding{Tenant: r.Tenant, Control: r.Control, OperationID: r.OperationID, IdempotencyKey: r.IdempotencyKey},
		ID: r.ID, Worker: worker, Operation: r.Operation, Expires: r.LeaseExpiresAt.Time, Attempt: int(r.AttemptCount), Schema: int(r.CommandSchemaVersion), Payload: r.CommandPayload}
	c.Target, err = lifecycleTarget(ctx, q, c)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func lifecycleChanged(n int64, err error) error {
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrLifecycleLease
	}
	return nil
}

func bindLifecycleSpace(ctx context.Context, q *sqlc.Queries, c domain.LifecycleCommand, r domain.RemoteSpace, from, to string) error {
	if r.ProvisioningKey != c.Target.ProvisioningKey || r.Revision < 1 || uuid.Validate(r.ID) != nil {
		return domain.ErrLifecycleLease
	}
	return lifecycleChanged(q.BindLifecycleSpace(ctx, sqlc.BindLifecycleSpaceParams{Tenant: c.Tenant, Control: c.Control, Command: c.OperationID,
		Remote: r.ID, Revision: r.Revision, CurrentState: from, NextState: to}))
}

// A provision can have succeeded remotely just before the response was lost.
// Persist its identity before sending a delete so another attempt uses exactly
// the same space, even if a slug is reassigned later.
func (s *Store) RecoverDeletion(ctx context.Context, c domain.LifecycleCommand, r domain.RemoteSpace) error {
	if c.Operation != "delete" || c.Target.Remote != "" {
		return domain.ErrLifecycleLease
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := bindLifecycleSpace(ctx, q, c, r, "deleting", "deleting"); err != nil {
			return err
		}
		_, err := q.CheckSpaceLease(ctx, sqlc.CheckSpaceLeaseParams{Job: c.ID, Worker: c.Worker, Expires: pgtype.Timestamp{Time: c.Expires, Valid: true}})
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrLifecycleLease
		}
		return err
	})
}

func (s *Store) SettleLifecycle(ctx context.Context, c domain.LifecycleCommand, r domain.LifecycleResult) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if r.Code == "" || r.Deletion != nil {
			target, err := lifecycleTarget(ctx, q, c)
			if err != nil {
				return err
			}
			if err := applyLifecycle(ctx, q, c, target, r); err != nil {
				return err
			}
		}
		return lifecycleChanged(q.FinishSpaceLifecycle(ctx, sqlc.FinishSpaceLifecycleParams{Job: c.ID, Worker: c.Worker, Expires: pgtype.Timestamp{Time: c.Expires, Valid: true}, Code: r.Code, Message: r.Message, DelaySeconds: c.RetrySeconds()}))
	})
}

func applyLifecycle(ctx context.Context, q *sqlc.Queries, c domain.LifecycleCommand, t domain.LifecycleTarget, r domain.LifecycleResult) error {
	switch c.Operation {
	case "provision":
		if r.Provision == nil {
			// A deletion won the race before the worker sent anything.
			if t.OperationID == c.OperationID && t.State == "provisioning" {
				return domain.ErrLifecycleLease
			}
			return nil
		}
		if t.OperationID != c.OperationID || t.ProvisioningKey != r.Provision.ProvisioningKey {
			return domain.ErrLifecycleLease
		}
		if t.State == "active" && t.Remote == r.Provision.ID && t.Revision >= r.Provision.Revision {
			return nil
		}
		return bindLifecycleSpace(ctx, q, c, *r.Provision, "provisioning", "active")
	case "delete":
		if t.State == "deleted" {
			return nil
		}
		if t.State != "deleting" || t.OperationID != c.OperationID || t.Remote != c.Target.Remote || t.ProvisioningKey != c.Target.ProvisioningKey {
			return domain.ErrLifecycleLease
		}
		return applySpaceDeletion(ctx, q, c, r)
	case "revoke":
		if t.Remote != c.Target.Remote || t.Remote == "" || r.RemoteDeleted && !t.Deleted(t.Remote, true) {
			return domain.ErrLifecycleLease
		}
		return nil
	default:
		return domain.ErrLifecycleLease
	}
}

func applySpaceDeletion(ctx context.Context, q *sqlc.Queries, c domain.LifecycleCommand, r domain.LifecycleResult) error {
	var revision int64
	if r.CancelProvision {
		if c.Target.Remote != "" || !c.Target.Unattempted && !r.RemoteAbsent {
			return domain.ErrLifecycleLease
		}
		msg := "Provision was canceled before delivery by permanent cleanup"
		if r.RemoteAbsent {
			msg = "Remote absence was confirmed by permanent cleanup"
		}
		if err := lifecycleChanged(q.CancelSpaceProvision(ctx, sqlc.CancelSpaceProvisionParams{Tenant: c.Tenant, Control: c.Control, Absent: r.RemoteAbsent, Message: msg})); err != nil {
			return err
		}
	} else {
		p := r.Deletion
		if p == nil || c.Target.Remote == "" || p.Revision < 1 || (p.Phase == "completed") != (r.Code == "") {
			return domain.ErrLifecycleLease
		}
		if p.Phase == "accepted" {
			return nil
		}
		if p.Phase != "irreversible" && p.Phase != "completed" {
			return domain.ErrLifecycleLease
		}
		stamp := p.IrreversibleAt.UTC()
		if stamp.IsZero() {
			stamp = time.Now().UTC()
		}
		if err := lifecycleChanged(q.MarkSpaceDeletionIrreversible(ctx, sqlc.MarkSpaceDeletionIrreversibleParams{Tenant: c.Tenant, Control: c.Control, Command: c.OperationID, Stamp: pgtype.Timestamp{Time: stamp, Valid: true}})); err != nil {
			return err
		}
		if p.Phase != "completed" {
			return nil
		}
		revision = p.Revision
	}
	return lifecycleChanged(q.FinishSpaceDeletion(ctx, sqlc.FinishSpaceDeletionParams{Tenant: c.Tenant, Control: c.Control, Command: c.OperationID, Revision: revision}))
}
