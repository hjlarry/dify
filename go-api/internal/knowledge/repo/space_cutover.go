package repo

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) SpaceReady(ctx context.Context, tenant string) (bool, error) {
	_, err := sqlc.New(s.Pool).ActiveSpaceCutover(ctx, tenant)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// NextCutover advances only the local portion of an empty workspace.
// A remote call runs outside this transaction. Its acknowledgement can
// advance the ledger only if the same command is still due on re-entry.
func (s *Store) NextCutover(ctx context.Context, tenant string, receipt *domain.CutoverReceipt) (*domain.CutoverCommand, error) {
	if uuid.Validate(tenant) != nil {
		return nil, domain.ErrProductOperation
	}
	var next *domain.CutoverCommand
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockKnowledgeWorkspace(ctx, tenant); err != nil {
			return missing(err, domain.ErrProductOperation)
		}
		if _, err := q.ActiveSpaceCutover(ctx, tenant); !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		params, hasAnchor, err := greenfieldWorkspace(ctx, q, tenant)
		if err != nil {
			return err
		}
		l, err := q.ReadSpaceCutover(ctx, params)
		if errors.Is(err, pgx.ErrNoRows) {
			if hasAnchor || receipt != nil {
				return domain.ErrProductOperation
			}
			if err = q.StartEmptyCutover(ctx, sqlc.StartEmptyCutoverParams{Tenant: tenant, Watermark: params.Watermark}); err != nil {
				return err
			}
			l, err = q.ReadSpaceCutover(ctx, params)
		}
		if err != nil {
			return err
		}
		if !l.EmptyWorkspace || !l.Eligible {
			return domain.ErrProductOperation
		}
		if !hasAnchor {
			if receipt != nil || l.Phase == "frozen" {
				return domain.ErrProductOperation
			}
			_, key := domain.ActivationAnchor(tenant)
			if err = q.RecordCutoverAnchor(ctx, sqlc.RecordCutoverAnchorParams{Tenant: tenant, Owner: params.Owner, Anchor: params.Anchor, ProvisionKey: key}); err != nil {
				return err
			}
		}
		next, err = advanceEmptyCutover(ctx, q, params, l, receipt)
		return err
	})
	if err != nil {
		return nil, err
	}
	return next, nil
}

func expectTransition(n int64, err error) error {
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrProductOperation
	}
	return nil
}

func advanceEmptyCutover(ctx context.Context, q *sqlc.Queries, p sqlc.ReadSpaceCutoverParams, l sqlc.ReadSpaceCutoverRow, r *domain.CutoverReceipt) (*domain.CutoverCommand, error) {
	// Bound a single transaction to the release's seven local transitions.
	for range 8 {
		if !l.EmptyWorkspace || !l.Eligible {
			return nil, domain.ErrProductOperation
		}
		var err error
		switch {
		case !l.Completed:
			stamp := time.Now().UTC().Truncate(time.Microsecond)
			err = expectTransition(q.AttestEmptyWorkspace(ctx, sqlc.AttestEmptyWorkspaceParams{Tenant: p.Tenant, Owner: p.Owner, Version: l.CasVersion,
				Stamp: pgtype.Timestamp{Time: stamp, Valid: true}, Digest: domain.EmptyShadowDigest(p.Owner, stamp), Evidence: []byte(domain.EmptyShadowEvidence)}))
		case !l.Attested:
			return nil, domain.ErrProductOperation
		case !l.Checked:
			err = expectTransition(q.ConfirmNoLegacyDependencies(ctx, sqlc.ConfirmNoLegacyDependenciesParams{Tenant: p.Tenant, Version: l.CasVersion}))
		case l.Phase == "shadow":
			c, e := domain.EmptyCutover(p.Tenant, domain.FreezeWorkspace, max(l.CasVersion, l.FreezeRevision)+1)
			if e != nil {
				return nil, e
			}
			if r == nil || r.Command != c {
				return &c, nil
			}
			if !r.Ack.Valid() {
				return nil, domain.ErrProductOperation
			}
			err = expectTransition(q.ConfirmEmptyFreeze(ctx, sqlc.ConfirmEmptyFreezeParams{
				Tenant: p.Tenant, Anchor: p.Anchor, Version: l.CasVersion, FreezeID: c.Trace, Revision: c.Revision, Digest: c.Digest,
				FrozenAt: pgtype.Timestamp{Time: r.Ack.Effective.UTC(), Valid: true}, RemoteUpdated: pgtype.Timestamp{Time: r.Ack.Updated.UTC(), Valid: true},
				Applied: r.Ack.Applied, Replayed: r.Ack.Replayed}))
			r = nil
		case l.Phase == "frozen" && l.Frozen:
			frozen, e := domain.EmptyCutover(p.Tenant, domain.FreezeWorkspace, l.FreezeRevision)
			if e != nil || frozen.Trace != l.FreezeID || frozen.Digest != l.FreezeDigest {
				return nil, domain.ErrProductOperation
			}
			if !l.FinalDelta {
				err = expectTransition(q.RecordCutoverDelta(ctx, sqlc.RecordCutoverDeltaParams{Tenant: p.Tenant, Version: l.CasVersion, FinalMark: p.Watermark, AppliedMark: p.Watermark}))
				break
			}
			c, e := domain.EmptyCutover(p.Tenant, domain.ActivateWorkspace, max(l.CasVersion, l.ActivationRevision)+1)
			if e != nil {
				return nil, e
			}
			if r == nil || r.Command != c {
				return &c, nil
			}
			if !r.Ack.Valid() {
				return nil, domain.ErrProductOperation
			}
			return nil, expectTransition(q.ConfirmEmptyActivation(ctx, sqlc.ConfirmEmptyActivationParams{
				Tenant: p.Tenant, Anchor: p.Anchor, Version: l.CasVersion, ActivationID: c.Trace, Revision: c.Revision, Digest: c.Digest,
				ActivatedAt: pgtype.Timestamp{Time: r.Ack.Effective.UTC(), Valid: true}, RemoteUpdated: pgtype.Timestamp{Time: r.Ack.Updated.UTC(), Valid: true},
				Applied: r.Ack.Applied, Replayed: r.Ack.Replayed}))
		default:
			return nil, domain.ErrProductOperation
		}
		if err != nil {
			return nil, err
		}
		l, err = q.ReadSpaceCutover(ctx, p)
		if err != nil {
			return nil, err
		}
	}
	return nil, domain.ErrProductOperation
}

func greenfieldWorkspace(ctx context.Context, q *sqlc.Queries, tenant string) (sqlc.ReadSpaceCutoverParams, bool, error) {
	owners, err := q.SpaceCutoverOwners(ctx, tenant)
	if err != nil {
		return sqlc.ReadSpaceCutoverParams{}, false, err
	}
	if len(owners) != 1 {
		return sqlc.ReadSpaceCutoverParams{}, false, domain.ErrProductOperation
	}
	anchor, key := domain.ActivationAnchor(tenant)
	params := sqlc.ReadSpaceCutoverParams{Tenant: tenant, Owner: owners[0], Anchor: anchor, Watermark: []byte(domain.ZeroSpaceWatermark)}
	rows, err := q.SpaceCutoverRecords(ctx, sqlc.SpaceCutoverRecordsParams{Tenant: tenant, Owner: params.Owner, ProvisionKey: key})
	if err != nil {
		return sqlc.ReadSpaceCutoverParams{}, false, err
	}
	if len(rows) > 1 || len(rows) == 1 && (!rows[0].Anchor || rows[0].ID != anchor) {
		return sqlc.ReadSpaceCutoverParams{}, false, domain.ErrProductOperation
	}

	return params, len(rows) > 0, nil
}

// GreenfieldStatus revalidates the owner and zero-state evidence on replays.
// A regular product grant alone cannot certify a fresh workspace.
func (s *Store) GreenfieldStatus(ctx context.Context, tenant string) (control.Status, error) {
	var status control.Status
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockKnowledgeWorkspace(ctx, tenant); err != nil {
			return err
		}
		if _, err := q.ActiveSpaceCutover(ctx, tenant); err != nil {
			return err
		}
		p, _, err := greenfieldWorkspace(ctx, q, tenant)
		if err != nil {
			return err
		}
		l, err := q.ReadSpaceCutover(ctx, p)
		if err != nil {
			return err
		}
		if !l.EmptyWorkspace {
			return domain.ErrProductOperation
		}
		status, err = controlStatus(ctx, q, tenant)
		return err
	})
	return status, err
}
