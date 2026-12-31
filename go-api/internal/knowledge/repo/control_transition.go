package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func confirmWorkspaceTransition(ctx context.Context, q *sqlc.Queries, version int64, at, cutoff time.Time, r domain.CutoverReceipt) error {
	c, ack := r.Command, r.Ack
	if !ack.Valid() {
		return domain.ErrProductOperation
	}
	switch c.Operation {
	case domain.FreezeWorkspace:
		return expectTransition(q.ConfirmWorkspaceFreeze(ctx, sqlc.ConfirmWorkspaceFreezeParams{
			Tenant: c.Tenant, Anchor: c.Control, Version: version, FreezeID: c.Trace, Revision: c.Revision, Digest: c.Digest,
			Tasks: c.Tasks, Stamp: controlStamp(at), FrozenAt: controlStamp(ack.Effective), RemoteUpdated: controlStamp(ack.Updated),
			Applied: ack.Applied, Replayed: ack.Replayed,
		}))
	case domain.ActivateWorkspace:
		return expectTransition(q.ConfirmWorkspaceActivation(ctx, sqlc.ConfirmWorkspaceActivationParams{
			Tenant: c.Tenant, Anchor: c.Control, Version: version, ActivationID: c.Trace, Revision: c.Revision, Digest: c.Digest,
			Stamp: controlStamp(at), Cutoff: controlStamp(cutoff), ActivatedAt: controlStamp(ack.Effective), RemoteUpdated: controlStamp(ack.Updated),
			Applied: ack.Applied, Replayed: ack.Replayed,
		}))
	default:
		return domain.ErrProductOperation
	}
}

func trustedShadow(l sqlc.KnowledgeFsWorkspaceCutoverLedger, source control.Watermark) bool {
	if !l.ShadowStartedAt.Valid || !l.ShadowCompletedAt.Valid || l.ShadowEvidenceDigest == nil ||
		l.ShadowProducer == nil || *l.ShadowProducer != control.ShadowProducer || l.ShadowCompletedByOperator == nil ||
		*l.ShadowCompletedByOperator != control.ShadowOperator || !l.ShadowCompletedByAccountID.Valid {
		return false
	}
	if l.ShadowTrafficZero {
		return l.ShadowObservationCount == 0 && len(l.ShadowTrafficZeroEvidence) > 0 && string(l.ShadowTrafficZeroEvidence) != "null"
	}
	var latest control.Watermark
	return l.ShadowObservationCount > 0 && l.ShadowWindowStartedAt.Valid && l.ShadowWindowEndedAt.Valid &&
		json.Unmarshal(l.ShadowLatestObservedRevision, &latest) == nil && latest.Covers(source)
}

func validFreezeEvidence(l sqlc.KnowledgeFsWorkspaceCutoverLedger, source control.Watermark) bool {
	if !l.FreezeAt.Valid || l.RemoteFreezeID == nil || l.RemoteFreezeDigest == nil || l.RemoteFreezeRevision == nil ||
		l.RemoteFreezeTaskWatermark == nil || *l.RemoteFreezeTaskWatermark != l.SourceTaskWatermark ||
		!l.RemoteFreezeControlSpaceID.Valid || !l.RemoteFreezeFrozenAt.Valid || !l.RemoteFreezeUpdatedAt.Valid ||
		!l.RemoteFreezeAcknowledgedAt.Valid || l.RemoteFreezeApplied == nil || l.RemoteFreezeReplayed == nil ||
		*l.RemoteFreezeApplied == *l.RemoteFreezeReplayed {
		return false
	}
	expected, err := domain.WorkspaceCutover(l.TenantID.String(), l.RemoteFreezeControlSpaceID.String(), domain.FreezeWorkspace, *l.RemoteFreezeRevision, source, l.SourceTaskWatermark)
	return err == nil && expected.Trace == *l.RemoteFreezeID && expected.Digest == *l.RemoteFreezeDigest
}

func zeroInventory(l sqlc.KnowledgeFsWorkspaceCutoverLedger, source control.Watermark) bool {
	var applied, final control.Watermark
	return source == (control.Watermark{}) && l.SourceTaskWatermark == 0 && l.AppliedTaskWatermark == 0 &&
		(l.FinalTaskWatermark == nil || *l.FinalTaskWatermark == 0) &&
		json.Unmarshal(l.AppliedRevisionWatermark, &applied) == nil && applied == source &&
		(len(l.FinalRevisionWatermark) == 0 || json.Unmarshal(l.FinalRevisionWatermark, &final) == nil && final == source)
}

func cutoverAnchor(ctx context.Context, q *sqlc.Queries, l sqlc.KnowledgeFsWorkspaceCutoverLedger, source control.Watermark, expected string) (string, error) {
	tenant := l.TenantID.String()
	id, err := q.ActiveCutoverAnchor(ctx, sqlc.ActiveCutoverAnchorParams{Tenant: tenant, Anchor: expected})
	if !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	anchor, key := domain.ActivationAnchor(tenant)
	if expected != "" && expected != anchor || !zeroInventory(l, source) {
		return "", errors.New("expected an active workspace control space")
	}
	owner := l.ShadowCompletedByAccountID.String()
	rows, err := q.SpaceCutoverRecords(ctx, sqlc.SpaceCutoverRecordsParams{Tenant: tenant, Owner: owner, ProvisionKey: key})
	if err != nil {
		return "", err
	}
	if len(rows) > 1 || len(rows) == 1 && (!rows[0].Anchor || rows[0].ID != anchor) {
		return "", errors.New("inconsistent workspace audit anchor")
	}
	if len(rows) == 0 {
		if expected != "" {
			return "", errors.New("workspace audit anchor disappeared during transition")
		}
		err = q.RecordCutoverAnchor(ctx, sqlc.RecordCutoverAnchorParams{Tenant: tenant, Owner: owner, Anchor: anchor, ProvisionKey: key})
	}
	return anchor, err
}

func nextControlCommand(ctx context.Context, q *sqlc.Queries, r domain.CutoverRequest, expected string) (domain.CutoverCommand, error) {
	var empty domain.CutoverCommand
	if _, err := q.LockRepairWorkspace(ctx, r.Tenant); err != nil {
		return empty, err
	}
	l, err := q.LockControlLedger(ctx, r.Tenant)
	if err != nil {
		return empty, err
	}
	if l.CasVersion != r.Version || r.At.IsZero() {
		return empty, errors.New("expected current ledger version and transition time")
	}
	var source control.Watermark
	if json.Unmarshal(l.SourceRevisionWatermark, &source) != nil || !trustedShadow(l, source) {
		return empty, errors.New("incomplete or stale shadow evidence")
	}
	if !l.LegacyDependencyReady || !l.LegacyDependencyCheckedAt.Valid {
		return empty, errors.New("legacy dependency check has not passed")
	}
	blocked, err := q.ControlGatesOpen(ctx, sqlc.ControlGatesOpenParams{Tenant: r.Tenant, Ledger: l.ID.String()})
	if err != nil {
		return empty, err
	}
	if blocked {
		return empty, errors.New("unresolved migration issues, differences or quarantined sources")
	}
	revision, mark, tasks := l.CasVersion, source, l.SourceTaskWatermark
	switch r.Operation {
	case domain.FreezeWorkspace:
		if l.Phase != "shadow" || r.At.After(time.Now()) {
			return empty, errors.New("invalid freeze phase or timestamp")
		}
		if l.RemoteFreezeRevision != nil {
			revision = max(revision, *l.RemoteFreezeRevision)
		}
	case domain.ActivateWorkspace:
		if l.Phase != "frozen" || !r.Cutoff.After(r.At) || !validFreezeEvidence(l, source) {
			return empty, errors.New("invalid freeze evidence or rollback cutoff")
		}
		// The shadow window covered the original inventory. Deltas captured
		// after the freeze must be applied in full before switching routes.
		if l.FinalTaskWatermark == nil || *l.FinalTaskWatermark != l.AppliedTaskWatermark ||
			!equalControlEvidence(l.FinalRevisionWatermark, l.AppliedRevisionWatermark) || json.Unmarshal(l.FinalRevisionWatermark, &mark) != nil {
			return empty, errors.New("final delta has not been fully applied")
		}
		tasks = l.AppliedTaskWatermark
		if l.RemoteActivationRevision != nil {
			revision = max(revision, *l.RemoteActivationRevision)
		}
	default:
		return empty, domain.ErrProductOperation
	}
	anchor, err := cutoverAnchor(ctx, q, l, source, expected)
	if err != nil {
		return empty, err
	}
	return domain.WorkspaceCutover(r.Tenant, anchor, r.Operation, revision+1, mark, tasks)
}

// Each call locks the workspace and re-evaluates all gates. A remote
// receipt can advance only the exact transition that is still due.
func (s *Store) TransitionWorkspace(ctx context.Context, r domain.CutoverRequest, receipt *domain.CutoverReceipt) (domain.CutoverCommand, error) {
	var command domain.CutoverCommand
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		anchor := ""
		if receipt != nil {
			anchor = receipt.Command.Control
		}
		next, err := nextControlCommand(ctx, q, r, anchor)
		if err != nil {
			return err
		}
		command = next
		if receipt == nil {
			return nil
		}
		if next != receipt.Command {
			return errors.New("workspace evidence changed after remote acknowledgement")
		}
		return confirmWorkspaceTransition(ctx, q, r.Version, r.At, r.Cutoff, *receipt)
	})
	return command, err
}
