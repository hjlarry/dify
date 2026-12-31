package repo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ResolveQuarantine(ctx context.Context, in control.QuarantineResolutionInput, apply bool) (control.Record, error) {
	if in.At.After(time.Now()) {
		return nil, errors.New("resolution cannot be in the future")
	}
	report := control.Record{"tenant_id": in.Tenant, "source_kind": in.Kind, "source_id": in.Source, "applied": apply, "replayed": false}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		l, err := q.LockControlInventory(ctx, in.Tenant)
		if err != nil {
			return err
		}
		stamp := controlStamp(in.At)
		r, err := q.ReadControlQuarantine(ctx, sqlc.ReadControlQuarantineParams{
			Tenant: in.Tenant, Ledger: l.ID, Kind: in.Kind, Source: in.Source, Actor: in.Actor, OperatorName: in.Operator, Stamp: stamp, Evidence: in.Evidence,
		})
		if err != nil {
			return missing(err, errors.New("quarantine item not found"))
		}
		report["row_version"], report["disposition"] = r.RowVersion, r.Disposition
		if r.Disposition == "resolved" {
			if !r.Identical || r.RowVersion != in.Version+1 {
				return errors.New("quarantine already resolved with different evidence")
			}
			report["replayed"] = true
			return nil
		}
		switch l.Phase {
		case "cutover", "observing", "ready_for_cleanup":
			return errors.New("quarantine resolution closed after cutover")
		}
		if in.Version != r.RowVersion {
			return errors.New("quarantine item version changed")
		}
		if err = in.CheckEvidence(r.Disposition, r.RemoteID, l.SourceTaskWatermark); err != nil {
			return err
		}
		if in.Kind == "legacy_api_key" {
			p := in.Proof
			_, err = q.VerifyControlRotation(ctx, sqlc.VerifyControlRotationParams{
				Tenant: in.Tenant, Control: p.Control, Credential: p.Credential, Revision: p.Revision, Remote: p.Remote, Stamp: stamp,
				LegacyPrefix: r.LegacyPrefix, LegacyLast4: r.LegacyLast4,
			})
			if err != nil {
				return missing(err, errors.New("matching replacement credential required"))
			}
		}
		if !apply {
			return nil
		}
		report["row_version"], report["disposition"] = r.RowVersion+1, "resolved"
		return expectTransition(q.ResolveControlQuarantine(ctx, sqlc.ResolveControlQuarantineParams{
			Tenant: in.Tenant, Ledger: l.ID, Kind: in.Kind, Source: in.Source, Actor: in.Actor, OperatorName: in.Operator, Stamp: stamp, Evidence: in.Evidence,
			Version: in.Version, Disposition: r.Disposition,
		}))
	})
	return report, err
}
