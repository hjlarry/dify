package repo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// The caller runs this bounded sweep only when Go owns shared maintenance.
// Cleanup intent survives a failed object-store deletion or process restart.
func (s *Store) CleanupExternal(ctx context.Context, now time.Time, limit int) ([]domain.ExternalFile, error) {
	var files []domain.ExternalFile
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM external_agent_verifications WHERE id IN (
   SELECT id FROM external_agent_verifications WHERE expires_at<=$1 ORDER BY expires_at LIMIT $2 FOR UPDATE SKIP LOCKED)`, now, limit)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `WITH exp AS (SELECT tenant_id,id FROM external_agent_invocations WHERE deleted_at IS NULL
   AND coalesce(least(test_expires_at,retention_expires_at)<=$1,false)
   AND local_state NOT IN ('waiting','retry_pending') ORDER BY updated_at LIMIT $2 FOR UPDATE SKIP LOCKED),
   receipts AS (DELETE FROM external_agent_trace_receipts t USING exp e WHERE t.tenant_id=e.tenant_id AND t.invocation_id=e.id),
   steps AS (DELETE FROM external_agent_trace_steps t USING exp e WHERE t.tenant_id=e.tenant_id AND t.invocation_id=e.id),
   records AS (DELETE FROM external_agent_trace_records t USING exp e WHERE t.tenant_id=e.tenant_id AND t.invocation_id=e.id),
   usage AS (DELETE FROM external_agent_trace_usage_summaries t USING exp e WHERE t.tenant_id=e.tenant_id AND t.invocation_id=e.id),
   targets AS (DELETE FROM external_agent_trace_targets t USING exp e WHERE t.tenant_id=e.tenant_id AND t.invocation_id=e.id),
   deliveries AS (UPDATE external_agent_trace_deliveries d SET state='stopped',error_code='source_deleted_or_expired',
    encrypted_config='{}',trace_payload='{}',trace_url=NULL FROM exp e WHERE d.tenant_id=e.tenant_id AND d.invocation_id=e.id),
   leases AS (UPDATE external_agent_file_leases l SET released_at=$1,cleanup_after=$1 FROM exp e WHERE l.tenant_id=e.tenant_id AND l.invocation_id=e.id)
   UPDATE external_agent_invocations i SET deleted_at=$1,outputs=NULL,response_payload=NULL,request_payload='{}',
   job_config='{}',error_message=NULL,
   runtime_snapshot=runtime_snapshot||'{"deleted":true,"declared_outputs":[],"outputs":null,"parts":[],"job":{},"terminal_receipt":null,"error_message":null}'::jsonb
   FROM exp WHERE i.id=exp.id AND i.tenant_id=exp.tenant_id`, now, limit)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `WITH due AS (
   SELECT l.id FROM external_agent_file_leases l WHERE temporary_copy AND l.storage_key IS NOT NULL
   AND (expires_at<=$1 OR released_at IS NOT NULL OR write_state='planned' AND write_lease_until<=$1)
   AND (cleanup_after IS NULL OR cleanup_after<=$1) AND (write_lease_until IS NULL OR write_lease_until<=$1)
   AND NOT EXISTS(SELECT FROM upload_files u WHERE u.id=l.file_id AND (u.used OR u.created_by<>l.owner_id OR u.tenant_id<>l.tenant_id OR u.key<>l.storage_key))
   AND NOT EXISTS(SELECT FROM external_agent_file_leases x WHERE x.tenant_id=l.tenant_id AND x.file_id=l.file_id AND x.id<>l.id
    AND x.expires_at>$1 AND x.released_at IS NULL AND x.write_state IN ('planned','committed'))
   ORDER BY l.expires_at LIMIT $2 FOR UPDATE SKIP LOCKED)
   UPDATE external_agent_file_leases l SET released_at=coalesce(released_at,$1),cleanup_after=$1::timestamp+interval '5 minutes'
   FROM due WHERE l.id=due.id RETURNING l.id::text,l.tenant_id::text,l.file_id::text,l.storage_key`, now, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f domain.ExternalFile
			if err = rows.Scan(&f.ID, &f.Tenant, &f.File, &f.Key); err != nil {
				return err
			}
			files = append(files, f)
		}
		return rows.Err()
	})
	return files, err
}

func (s *Store) DiscardExternalFile(ctx context.Context, f domain.ExternalFile) error {
	_, err := s.Pool.Exec(ctx, `WITH gone AS (DELETE FROM external_agent_file_leases WHERE tenant_id=$1 AND id=$2
 AND file_id=$3 AND storage_key=$4 AND released_at IS NOT NULL AND temporary_copy RETURNING tenant_id,file_id,owner_id)
 DELETE FROM upload_files u USING gone g WHERE u.tenant_id=g.tenant_id AND u.id=g.file_id AND u.created_by=g.owner_id
 AND u.key=$4 AND NOT u.used`, f.Tenant, f.ID, f.File, f.Key)
	return err
}
