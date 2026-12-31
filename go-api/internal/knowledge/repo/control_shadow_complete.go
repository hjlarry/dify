package repo

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func equalControlEvidence(a, b []byte) bool {
	var left, right any
	return (len(a) == 0 || readEvidence(a, &left) == nil) && (len(b) == 0 || readEvidence(b, &right) == nil) && reflect.DeepEqual(left, right)
}

func equalControlStamp(a, b pgtype.Timestamp) bool {
	return a.Valid == b.Valid && (!a.Valid || a.Time.Equal(b.Time))
}

func matchesShadowCompletion(l sqlc.KnowledgeFsWorkspaceCutoverLedger, p sqlc.SealShadowEvidenceParams) bool {
	return equalControlStamp(l.ShadowCompletedAt, p.Stamp) &&
		equalControlStamp(l.ShadowWindowStartedAt, p.StartAt) && equalControlStamp(l.ShadowWindowEndedAt, p.EndAt) &&
		l.ShadowEvidenceDigest != nil && *l.ShadowEvidenceDigest == p.Digest && l.ShadowObservationCount == p.Total &&
		l.ShadowTrafficZero == p.TrafficZero && equalControlEvidence(l.ShadowTrafficZeroEvidence, p.Evidence) &&
		equalControlEvidence(l.ShadowLatestObservedRevision, p.Latest) && l.ShadowProducer != nil && *l.ShadowProducer == p.Producer &&
		l.ShadowCompletedByOperator != nil && *l.ShadowCompletedByOperator == p.OperatorName && l.ShadowCompletedByAccountID.String() == p.Actor
}

func (s *Store) CompleteShadow(ctx context.Context, in control.ShadowCompletionInput, apply bool) (control.Record, error) {
	var report control.Record
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		l, err := q.LockControlLedger(ctx, in.Tenant)
		if err != nil {
			return err
		}
		baseline, err := shadowBaseline(l)
		if err != nil {
			return err
		}
		rows, err := q.ListShadowEvidence(ctx, sqlc.ListShadowEvidenceParams{Tenant: in.Tenant, Ledger: l.ID.String()})
		if err != nil {
			return err
		}
		observations := make([]control.ShadowEvidence, len(rows))
		for i, row := range rows {
			observations[i] = control.ShadowEvidence{At: row.ObservedAt.Time, Producer: row.Producer, Digest: row.EvidenceDigest}
			if err = json.Unmarshal(row.ObservedRevision, &observations[i].Revision); err != nil {
				return err
			}
		}
		digest, latest, err := in.Summarize(l.ShadowStartedAt.Time, baseline, observations)
		if err != nil {
			return err
		}
		p := sqlc.SealShadowEvidenceParams{
			Tenant: in.Tenant, Version: in.Version, Producer: in.Producer, OperatorName: in.Operator, Actor: in.Actor, Stamp: controlStamp(in.At),
			StartAt: controlStamp(in.Start), EndAt: controlStamp(in.End), Total: int64(len(rows)), Digest: digest, TrafficZero: in.Zero, Evidence: in.Evidence,
		}
		if latest != nil {
			p.Latest, err = json.Marshal(latest)
			if err != nil {
				return err
			}
		}
		report = control.Record{"tenant_id": in.Tenant, "observation_count": p.Total, "traffic_zero": in.Zero, "evidence_digest": digest, "latest_observed_revision": latest, "applied": apply, "replayed": l.ShadowCompletedAt.Valid}
		if l.ShadowCompletedAt.Valid {
			if !matchesShadowCompletion(l, p) {
				return errors.New("shadow already completed with different evidence")
			}
			return nil
		}
		if in.Version != l.CasVersion {
			return errors.New("ledger version changed")
		}
		if !apply {
			return nil
		}
		return expectTransition(q.SealShadowEvidence(ctx, p))
	})
	return report, err
}
