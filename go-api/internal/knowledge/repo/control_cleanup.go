package repo

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) CleanupStatus(ctx context.Context, tenant, request string) (control.Record, error) {
	r, err := sqlc.New(s.Pool).CleanupAuthorizationStatus(ctx, sqlc.CleanupAuthorizationStatusParams{Tenant: tenant, Request: request})
	if err != nil {
		return nil, missing(err, errors.New("KnowledgeFS cleanup authorization not found"))
	}
	var row control.Record
	if err = readEvidence(r.Evidence, &row); err != nil {
		return nil, err
	}
	return control.CleanupStatus(row, r.IrreversibleCleanupAt.Time)
}

func lockCleanup(ctx context.Context, q *sqlc.Queries, p control.CleanupPlan) (sqlc.KnowledgeFsWorkspaceCutoverLedger, sqlc.KnowledgeFsCleanupAuthorization, error) {
	l, err := q.LockControlLedger(ctx, p.Tenant)
	if err != nil {
		return l, sqlc.KnowledgeFsCleanupAuthorization{}, err
	}
	a, err := q.LockCleanupAuthorization(ctx, sqlc.LockCleanupAuthorizationParams{Tenant: p.Tenant, Ledger: l.ID.String(), Request: p.Request})
	return l, a, missing(err, errors.New("cleanup authorization not found"))
}

func cleanupPlanReasons(l sqlc.KnowledgeFsWorkspaceCutoverLedger, a sqlc.KnowledgeFsCleanupAuthorization, p control.CleanupPlan, expected string) []string {
	reasons := []string{}
	if a.Status != expected {
		reasons = append(reasons, "cleanup authorization is not "+expected)
	}
	if l.CasVersion != p.Version {
		reasons = append(reasons, "cutover ledger CAS version changed")
	}
	if a.PlanDigest != p.Digest {
		reasons = append(reasons, "cleanup plan digest changed")
	}
	return reasons
}

func recheckCleanup(ctx context.Context, q *sqlc.Queries, l sqlc.KnowledgeFsWorkspaceCutoverLedger, a sqlc.KnowledgeFsCleanupAuthorization, started bool) ([]string, []sqlc.LoadCleanupCohortRow, error) {
	evidence, err := control.ParseInput[control.CleanupReadinessEvidenceInput](a.ReadinessEvidence)
	if err != nil || evidence.Tenant != l.TenantID.String() || evidence.Request != a.RequestID.String() || evidence.Digest != a.PlanDigest {
		return nil, nil, errors.New("stored cleanup evidence is inconsistent")
	}
	evidence.Version = l.CasVersion
	return cleanupReadiness(ctx, q, evidence, started)
}

func (s *Store) ApproveCleanup(ctx context.Context, in control.CleanupApprovalInput, apply bool) (control.Record, error) {
	report := control.Record{"tenant_id": in.Tenant, "request_id": in.Request, "applied": apply, "replayed": false}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		l, a, err := lockCleanup(ctx, q, in.CleanupPlan)
		if err != nil {
			return err
		}
		report["status"] = a.Status
		stamp, expiry := controlStamp(in.At), controlStamp(in.Expires)
		switch a.Status {
		case "approved":
			if a.PlanDigest != in.Digest || a.ApprovedByAccountID.String() != in.Actor || !equalControlStamp(a.ApprovedAt, stamp) || !equalControlStamp(a.ApprovalExpiresAt, expiry) {
				return errors.New("cleanup approval replay conflicts with persisted approval")
			}
			report["approvable"], report["reasons"], report["replayed"] = true, []string{}, true
			return nil
		case "started", "completed":
			return errors.New("cleanup authorization already started")
		}
		reasons := cleanupPlanReasons(l, a, in.CleanupPlan, "requested")
		reasons = append(reasons, in.ApprovalReasons(a.RequestedByAccountID.String(), time.Now())...)
		gates, _, err := recheckCleanup(ctx, q, l, a, false)
		if err != nil {
			return err
		}
		reasons = append(reasons, gates...)
		report["approvable"], report["reasons"] = len(reasons) == 0, reasons
		if !apply {
			return nil
		}
		if len(reasons) > 0 {
			return errors.New(strings.Join(reasons, "; "))
		}
		if err = expectTransition(q.AdvanceCleanupLedger(ctx, sqlc.AdvanceCleanupLedgerParams{Tenant: in.Tenant, Version: in.Version})); err != nil {
			return err
		}
		report["status"] = "approved"
		return expectTransition(q.ApproveControlCleanup(ctx, sqlc.ApproveControlCleanupParams{Tenant: in.Tenant, Ledger: l.ID.String(), Request: in.Request, Prior: a.RowVersion, Actor: in.Actor, Stamp: stamp, ExpiresAt: expiry, Version: l.CasVersion + 1}))
	})
	return report, err
}

// start only persists the irreversible fence. Execution of the reviewed
// external migration is never delegated to a Dify worker.
func (s *Store) StartCleanup(ctx context.Context, in control.CleanupStartInput, apply bool) (control.Record, error) {
	report := control.Record{"tenant_id": in.Tenant, "request_id": in.Request, "applied": apply, "replayed": false, "destructive_actions_executed": false}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if apply {
			if err := q.LockCleanupCohort(ctx); err != nil {
				return err
			}
		}
		l, a, err := lockCleanup(ctx, q, in.CleanupPlan)
		if err != nil {
			return err
		}
		stamp := controlStamp(in.At)
		report["status"], report["irreversible_cleanup_at"] = a.Status, control.CleanupTime(l.IrreversibleCleanupAt.Time)
		switch a.Status {
		case "started":
			if a.PlanDigest != in.Digest || a.StartedByAccountID.String() != in.Actor || !equalControlStamp(a.StartedAt, stamp) {
				return errors.New("cleanup start conflicts with persisted fence")
			}
			report["startable"], report["replayed"], report["reasons"] = true, true, []string{}
			return nil
		case "completed":
			return errors.New("cleanup authorization already completed")
		}
		reasons := cleanupPlanReasons(l, a, in.CleanupPlan, "approved")
		now := time.Now()
		if !a.ApprovedAt.Valid || in.At.Before(a.ApprovedAt.Time) {
			reasons = append(reasons, "cleanup start predates approval")
		}
		if in.At.After(now) {
			reasons = append(reasons, "cleanup start cannot be future-dated")
		}
		if !a.ApprovalExpiresAt.Valid || !now.Before(a.ApprovalExpiresAt.Time) {
			reasons = append(reasons, "cleanup approval has expired")
		}
		gates, rows, err := recheckCleanup(ctx, q, l, a, false)
		if err != nil {
			return err
		}
		reasons = append(reasons, gates...)
		report["startable"], report["reasons"] = len(reasons) == 0, reasons
		if !apply {
			return nil
		}
		if len(reasons) > 0 {
			return errors.New(strings.Join(reasons, "; "))
		}
		ids := make([]string, len(rows))
		for i, r := range rows {
			ids[i] = r.KnowledgeFsWorkspaceCutoverLedger.TenantID.String()
		}
		n, err := q.FenceCleanupCohort(ctx, sqlc.FenceCleanupCohortParams{Stamp: stamp, Tenants: ids})
		if err != nil {
			return err
		}
		if n == 0 || n != int64(len(rows)) {
			return errors.New("workspace cohort changed before cleanup start")
		}
		report["status"], report["irreversible_cleanup_at"] = "started", control.CleanupTime(in.At)
		return expectTransition(q.StartControlCleanup(ctx, sqlc.StartControlCleanupParams{Tenant: in.Tenant, Ledger: l.ID.String(), Request: in.Request, Prior: a.RowVersion, Actor: in.Actor, Stamp: stamp, Version: l.CasVersion + 1}))
	})
	return report, err
}

// CompleteCleanup records the operator's attestation. Only a committed or
// replayed attestation can report destructive actions as executed.
func (s *Store) CompleteCleanup(ctx context.Context, in control.CleanupCompletionEvidenceInput, apply bool) (control.Record, error) {
	report := control.Record{"tenant_id": in.Tenant, "request_id": in.Request, "applied": apply, "replayed": false, "destructive_actions_executed": false}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if apply {
			if err := q.LockCleanupCohort(ctx); err != nil {
				return err
			}
		}
		l, a, err := lockCleanup(ctx, q, in.CleanupPlan)
		if err != nil {
			return err
		}
		stamp := controlStamp(in.At)
		report["status"] = a.Status
		if a.Status == "completed" {
			if a.PlanDigest != in.Digest || a.CompletedByAccountID.String() != in.Actor || !equalControlStamp(a.CompletedAt, stamp) || !equalControlEvidence(a.CompletionEvidence, in.Evidence) {
				return errors.New("cleanup completion replay does not match persisted evidence")
			}
			report["completable"], report["replayed"], report["reasons"], report["destructive_actions_executed"] = true, true, []string{}, true
			return nil
		}
		reasons := cleanupPlanReasons(l, a, in.CleanupPlan, "started")
		if in.Bundle != a.PlanDigest {
			reasons = append(reasons, "executed migration bundle does not match the approved plan")
		}
		if !a.StartedAt.Valid || in.At.Before(a.StartedAt.Time) {
			reasons = append(reasons, "cleanup completion predates the irreversible start")
		}
		if in.At.After(time.Now()) {
			reasons = append(reasons, "cleanup completion cannot be future-dated")
		}
		gates, rows, err := recheckCleanup(ctx, q, l, a, true)
		if err != nil {
			return err
		}
		reasons = append(reasons, gates...)
		if a.StartedAt.Valid {
			for _, row := range rows {
				candidate := row.KnowledgeFsWorkspaceCutoverLedger
				if !equalControlStamp(candidate.IrreversibleCleanupAt, a.StartedAt) {
					reasons = append(reasons, "Workspace "+candidate.TenantID.String()+": irreversible cleanup fence changed")
				}
			}
		}
		report["completable"], report["reasons"] = len(reasons) == 0, reasons
		if !apply {
			return nil
		}
		if len(reasons) > 0 {
			return errors.New(strings.Join(reasons, "; "))
		}
		if err = expectTransition(q.AdvanceCleanupLedger(ctx, sqlc.AdvanceCleanupLedgerParams{Tenant: in.Tenant, Version: in.Version})); err != nil {
			return err
		}
		if err = expectTransition(q.CompleteControlCleanup(ctx, sqlc.CompleteControlCleanupParams{Tenant: in.Tenant, Ledger: l.ID.String(), Request: in.Request, Prior: a.RowVersion, Actor: in.Actor, Stamp: stamp, Version: l.CasVersion + 1, Evidence: in.Evidence})); err != nil {
			return err
		}
		report["status"], report["destructive_actions_executed"] = "completed", true
		return nil
	})
	return report, err
}
