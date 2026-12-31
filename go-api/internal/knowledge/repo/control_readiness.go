package repo

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func validActivationEvidence(l sqlc.KnowledgeFsWorkspaceCutoverLedger) bool {
	if l.RemoteActivationID == nil || l.RemoteActivationRevision == nil || l.RemoteActivationDigest == nil ||
		!l.RemoteActivationControlSpaceID.Valid || !l.RemoteActivationActivatedAt.Valid || !l.RemoteActivationUpdatedAt.Valid ||
		!l.RemoteActivationAcknowledgedAt.Valid || l.RemoteActivationApplied == nil || l.RemoteActivationReplayed == nil ||
		*l.RemoteActivationApplied == *l.RemoteActivationReplayed || l.FinalTaskWatermark == nil {
		return false
	}
	var revision control.Watermark
	if json.Unmarshal(l.FinalRevisionWatermark, &revision) != nil {
		return false
	}
	c, err := domain.WorkspaceCutover(l.TenantID.String(), l.RemoteActivationControlSpaceID.String(), domain.ActivateWorkspace, *l.RemoteActivationRevision, revision, *l.FinalTaskWatermark)
	return err == nil && c.Trace == *l.RemoteActivationID && c.Digest == *l.RemoteActivationDigest
}

func cleanupReadiness(ctx context.Context, q *sqlc.Queries, in control.CleanupReadinessEvidenceInput, irreversible bool) ([]string, []sqlc.LoadCleanupCohortRow, error) {
	rows, err := q.LoadCleanupCohort(ctx)
	if err != nil {
		return nil, nil, err
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.KnowledgeFsWorkspaceCutoverLedger.TenantID.String()
	}
	now := time.Now().UTC()
	reasons := in.CohortReasons(now, ids)
	for i, row := range rows {
		workspace := row.KnowledgeFsWorkspaceCutoverLedger
		add := func(reason string) {
			if ids[i] != in.Tenant {
				reason = "Workspace " + ids[i] + ": " + reason
			}
			reasons = append(reasons, reason)
		}
		if ids[i] == in.Tenant && workspace.CasVersion != in.Version {
			add("cutover ledger CAS version changed")
		}
		checkCleanupWorkspace(in, row, now, irreversible, add)
	}
	return reasons, rows, nil
}

func checkCleanupWorkspace(in control.CleanupReadinessEvidenceInput, row sqlc.LoadCleanupCohortRow, now time.Time, irreversible bool, add func(string)) {
	l := row.KnowledgeFsWorkspaceCutoverLedger
	if l.Phase != "ready_for_cleanup" {
		add("workspace is not ready_for_cleanup")
	}
	if irreversible && !l.IrreversibleCleanupAt.Valid {
		add("irreversible cleanup fence is missing")
	}
	if !irreversible && l.IrreversibleCleanupAt.Valid {
		add("irreversible cleanup has already started")
	}
	completed := l.ObservationCompletedAt
	if !completed.Valid {
		add("production observation is not persisted as complete")
	}
	if !completed.Valid || !l.ObservationWindowEndsAt.Valid {
		add("observation window evidence is incomplete")
	} else if completed.Time.Before(l.ObservationWindowEndsAt.Time) {
		add("persisted observation window has not elapsed")
	}
	if !completed.Valid || !l.MaximumTaskExpiresAt.Valid {
		add("maximum task TTL evidence is incomplete")
	} else if completed.Time.Before(l.MaximumTaskExpiresAt.Time) {
		add("persisted maximum task TTL has not elapsed")
	}
	if completed.Valid && in.Observed.Before(completed.Time) {
		add("cleanup evidence predates completed observation")
	}
	if !l.RollbackCutoffAt.Valid || in.Observed.Before(l.RollbackCutoffAt.Time) || now.Before(l.RollbackCutoffAt.Time) {
		add("rollback cutoff has not elapsed")
	}
	if !l.CutoverAt.Valid || in.WindowStart.Before(l.CutoverAt.Time) {
		add("legacy route zero window predates cutover")
	}
	if completed.Valid && (in.Backup.Before(completed.Time) || in.Restore.Before(completed.Time)) {
		add("backup and restore drill must be verified after observation completion")
	}
	if !l.LegacyDependencyReady || !l.LegacyDependencyCheckedAt.Valid {
		add("legacy snapshot/FK dependency dashboard is not ready")
	}
	if row.OpenIssues {
		add("open migration issues remain")
	}
	if row.OpenDiffs {
		add("open shadow authorization differences remain")
	}
	var smoke struct {
		Tenant string `json:"tenant_id"`
	}
	if !control.SmokePassed(l.SmokeResults) || json.Unmarshal(l.SmokeResults, &smoke) != nil || smoke.Tenant != l.TenantID.String() {
		add("cutover smoke evidence is incomplete")
	}
	var source control.Watermark
	if json.Unmarshal(l.SourceRevisionWatermark, &source) != nil || !validFreezeEvidence(l, source) {
		add("remote Workspace freeze evidence is incomplete or inconsistent")
	}
	if !validActivationEvidence(l) {
		add("remote Workspace activation evidence is incomplete or inconsistent")
	}
	if len(l.FinalRevisionWatermark) == 0 || !equalControlEvidence(l.FinalRevisionWatermark, l.AppliedRevisionWatermark) || l.FinalTaskWatermark == nil || *l.FinalTaskWatermark != l.AppliedTaskWatermark {
		add("final delta watermarks are not fully applied")
	}
	if !l.ProductRoutesEnabled || !l.CapabilityV2Enabled || !l.IntegratedModeEnabled || !l.LegacyAclReadOnly {
		add("atomic cutover feature state is not fully enabled")
	}
}

func (s *Store) RequestCleanup(ctx context.Context, in control.CleanupReadinessEvidenceInput, apply bool) (control.Record, error) {
	report := control.Record{"tenant_id": in.Tenant, "request_id": in.Request, "status": "dry_run", "applied": apply, "operator_attested_evidence": true}
	targets, err := json.Marshal(in.Targets)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		l, err := q.LockControlInventory(ctx, in.Tenant)
		if err != nil {
			return err
		}
		auth, err := q.LockCleanupAuthorization(ctx, sqlc.LockCleanupAuthorizationParams{Tenant: in.Tenant, Request: in.Request, Ledger: l.ID})
		replay := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if replay {
			if auth.PlanDigest != in.Digest || !equalControlEvidence(auth.Targets, targets) || !equalControlEvidence(auth.ReadinessEvidence, in.Evidence) {
				return errors.New("cleanup request ID reused with different evidence")
			}
			in.Version = l.CasVersion
			report["status"] = auth.Status
		}
		reasons, _, err := cleanupReadiness(ctx, q, in, false)
		if err != nil {
			return err
		}
		report["replayed"], report["reasons"], report["ready"] = replay, reasons, len(reasons) == 0
		if !apply || replay {
			return nil
		}
		if len(reasons) > 0 {
			return errors.New(strings.Join(reasons, "; "))
		}
		if err = expectTransition(q.AdvanceCleanupLedger(ctx, sqlc.AdvanceCleanupLedgerParams{Tenant: in.Tenant, Version: in.Version})); err != nil {
			return err
		}
		report["status"] = "requested"
		return q.RequestControlCleanup(ctx, sqlc.RequestControlCleanupParams{Tenant: in.Tenant, Ledger: l.ID, Request: in.Request, SchemaVersion: in.Schema, Digest: in.Digest, Targets: targets, Evidence: in.Evidence, Actor: in.Actor, Stamp: controlStamp(in.Requested), Version: l.CasVersion + 1})
	})
	return report, err
}
