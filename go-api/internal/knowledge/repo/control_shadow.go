package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func shadowBaseline(l sqlc.KnowledgeFsWorkspaceCutoverLedger) (control.Watermark, error) {
	var required control.Watermark
	if l.Phase != "shadow" || !l.ShadowStartedAt.Valid {
		return required, errors.New("expected a started shadow phase")
	}
	raw := l.FinalRevisionWatermark
	if len(raw) == 0 {
		raw = l.SourceRevisionWatermark
	}
	err := json.Unmarshal(raw, &required)
	return required, err
}

func (s *Store) ReportShadow(ctx context.Context, items []control.ShadowAuthorizationObservationInput, apply bool) (control.Record, error) {
	if len(items) == 0 {
		return nil, errors.New("empty shadow report")
	}
	tenant := items[0].Tenant
	counts := map[string]int{}
	var replayed, open int
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		l, err := q.LockControlLedger(ctx, tenant)
		if err != nil {
			return err
		}
		required, err := shadowBaseline(l)
		if err != nil {
			return err
		}
		for _, item := range items {
			replay, err := recordShadow(ctx, q, l, item, required, apply)
			if err != nil {
				return err
			}
			counts[item.Decision()]++
			if replay {
				replayed++
			}
		}
		if !apply {
			open = len(items) - counts["match"]
			return nil
		}
		n, err := q.CountShadowDifferences(ctx, sqlc.CountShadowDifferencesParams{Tenant: tenant, Ledger: l.ID.String()})
		open = int(n)
		return err
	})
	if err != nil {
		return nil, err
	}
	return control.Record{"tenant_id": tenant, "matches": counts["match"], "tightened": counts["tightened"], "expanded": counts["expanded"], "unknown": counts["unknown"],
		"open_diffs": open, "applied": apply, "recorded": len(items) - replayed, "replayed": replayed}, nil
}

func recordShadow(ctx context.Context, q *sqlc.Queries, l sqlc.KnowledgeFsWorkspaceCutoverLedger, item control.ShadowAuthorizationObservationInput, required control.Watermark, apply bool) (bool, error) {
	stamp, err := item.Check(l.TenantID.String(), l.ShadowStartedAt.Time, required)
	if err != nil {
		return false, err
	}
	digest, err := control.EvidenceDigest(item)
	if err != nil {
		return false, err
	}
	key := sqlc.LockShadowDifferenceParams{Tenant: item.Tenant, Ledger: l.ID.String(), DiffKey: item.Key}
	replay, err := q.ShadowObservationExists(ctx, sqlc.ShadowObservationExistsParams{Tenant: key.Tenant, Ledger: key.Ledger, DiffKey: key.DiffKey, Digest: digest})
	if err != nil || replay {
		return replay, err
	}
	if l.ShadowCompletedAt.Valid {
		return false, errors.New("shadow evidence already complete")
	}
	version := int64(-1)
	existing, err := q.LockShadowDifference(ctx, key)
	if err == nil {
		var prior control.Watermark
		if json.Unmarshal(existing.ObservedRevision, &prior) != nil || !item.CanReplace(existing.Decision, prior) {
			return false, errors.New("shadow difference key was reused without a safe re-evaluation")
		}
		version = existing.RowVersion
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if !apply {
		return false, nil
	}
	revision, err := json.Marshal(item.Revision)
	if err != nil {
		return false, err
	}
	var space string
	if item.Control != nil {
		space = *item.Control
	}
	// A missing legacy decision is recorded as denied. The evidence digest
	// above still covers the assertion actually made by the producer.
	return false, expectTransition(q.AppendShadowObservation(ctx, sqlc.AppendShadowObservationParams{
		Tenant: key.Tenant, Ledger: key.Ledger, DiffKey: key.DiffKey, Producer: item.Producer, Control: space, Principal: item.Principal,
		Legacy: item.Legacy, Allowed: item.Legacy != nil && item.Allowed, Decision: item.Decision(), Reason: item.Reason, Revision: revision,
		Stamp: controlStamp(stamp), Digest: digest, PriorVersion: version,
	}))
}
