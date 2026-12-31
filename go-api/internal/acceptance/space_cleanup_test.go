package acceptance_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestSpaceCleanupStatus(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, req := uuid.NewString(), uuid.NewString()
	d.setupShadow(tenant)
	status := func() object { return d.controlCommand("cleanup-status", "--tenant-id", tenant, "--request-id", req) }
	d.operatorCommand(false, "", spaceCommand, "cleanup-status", "--tenant-id", tenant, "--request-id", req)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_cleanup_authorizations(tenant_id,ledger_id,request_id,plan_schema_version,plan_digest,targets,
 readiness_evidence,requested_by_account_id,requested_at,readiness_ledger_cas_version)
 SELECT tenant_id,id,$2,'knowledge-fs-p9-cleanup/v1','digest','[]','{"observed_at":"2026-01-01T09:00:00+08:00"}',
 gen_random_uuid(),'2026-01-01T01:02:03.004',cas_version FROM knowledge_fs_workspace_cutover_ledgers WHERE tenant_id=$1`, tenant, req)
	got := status()
	if got["status"] != "requested" || got["destructive_actions_executed"] != false || got["irreversible_cleanup_at"] != nil || got["requested_at"] != "2026-01-01T01:02:03.004000Z" || got["readiness_evidence"].(object)["observed_at"] != "2026-01-01T09:00:00+08:00" || got["ledger_id"] != nil {
		t.Fatal(got)
	}
	d.operatorCommand(false, "", spaceCommand, "cleanup-status", "--tenant-id", uuid.NewString(), "--request-id", req)
}
