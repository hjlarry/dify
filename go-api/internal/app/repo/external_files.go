package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func bindTestInputs(ctx context.Context, tx pgx.Tx, v *domain.ExternalRun) error {
	ids, _ := v.Job["input_lease_ids"].([]string)
	// A worker reloads the previous attempt from its JSON snapshot.
	if saved, ok := v.Job["input_lease_ids"].([]any); ok {
		for _, value := range saved {
			id, ok := value.(string)
			if !ok || uuid.Validate(id) != nil {
				return domain.ErrExternalGone
			}
			ids = append(ids, id)
		}
	}
	if v.RetryOf != "" && len(ids)+1 != len(v.Parts) {
		return domain.ErrExternalGone
	}
	bound := make([]string, 0, len(ids))
	for index, id := range ids {
		var file, owner string
		err := tx.QueryRow(ctx, `SELECT file_id::text,coalesce(invocation_id::text,'') FROM external_agent_file_leases
  WHERE id=$1 AND tenant_id=$2 AND owner_id=$3 AND agent_id=$4 AND page_session_id=$5 AND purpose='input'
  AND write_state='committed' AND released_at IS NULL AND expires_at>now() AND created_at>now()-interval '24 hours' FOR UPDATE`,
			id, v.Owner.Tenant, v.Owner.Actor, v.Agent, v.Job["page_session_id"]).Scan(&file, &owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrExternalGone
		}
		if err != nil {
			return err
		}
		if v.RetryOf != "" {
			ref, _ := v.Parts[index+1]["fileRef"].(map[string]any)
			if owner != v.RetryOf || ref["file_id"] != file {
				return domain.ErrExternalGone
			}
		}
		if owner == "" || owner == v.ID {
			_, err = tx.Exec(ctx, `UPDATE external_agent_file_leases SET invocation_id=$1,expires_at=created_at+interval '24 hours'
    WHERE tenant_id=$2 AND id=$3`, v.ID, v.Owner.Tenant, id)
		} else {
			// Reusing an input in another test must retain the first invocation's lease.
			err = tx.QueryRow(ctx, `WITH existing AS (
    SELECT id FROM external_agent_file_leases WHERE tenant_id=$2 AND invocation_id=$1 AND owner_id=$4 AND file_id=$5
    AND purpose='input' AND released_at IS NULL AND expires_at>now() LIMIT 1
   ), copied AS (
    INSERT INTO external_agent_file_leases(id,tenant_id,file_id,owner_id,purpose,expires_at,invocation_id,agent_id,page_session_id,
    temporary_copy,created_at,storage_key,content_hash,size,media_type,file_value,write_state)
    SELECT public.uuidv7(),tenant_id,file_id,owner_id,'input',expires_at,$1,agent_id,page_session_id,temporary_copy,created_at,
    storage_key,content_hash,size,media_type,file_value,'committed' FROM external_agent_file_leases
    WHERE tenant_id=$2 AND id=$3 AND NOT EXISTS(SELECT FROM existing) RETURNING id)
    SELECT id::text FROM existing UNION ALL SELECT id::text FROM copied`, v.ID, v.Owner.Tenant, id, v.Owner.Actor, file).Scan(&id)
		}
		if err != nil {
			return err
		}
		if v.RetryOf == "" {
			v.Parts = append(v.Parts, map[string]any{"fileRef": map[string]any{"file_id": file, "kind": "upload"}})
		}
		bound = append(bound, id)
	}
	v.Job["input_lease_ids"] = bound
	return nil
}

func (s *Store) PlanExternalFile(ctx context.Context, sc domain.Scope, f *domain.ExternalFile, count, total int) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// Serialize both input reservations and later output writes with page leave.
		if f.Page != "" {
			if err := externalWriter(ctx, tx, sc, true); err != nil {
				return err
			}
			if err := externalPageActive(ctx, tx, sc, f.Page); err != nil {
				return err
			}
		}
		if f.Purpose == "input" {
			var n, size int
			err := tx.QueryRow(ctx, `SELECT count(*),coalesce(sum(bytes),0) FROM (
    SELECT file_id,max(size) bytes FROM external_agent_file_leases WHERE tenant_id=$1 AND owner_id=$2 AND agent_id=$3
    AND page_session_id=$4 AND purpose='input' AND write_state IN ('planned','committed') AND released_at IS NULL
    AND expires_at>now() GROUP BY file_id) q`, sc.Tenant, sc.Account, sc.Agent, f.Page).Scan(&n, &size)
			if err != nil {
				return err
			}
			if n >= count || size+f.Size > total {
				return domain.ErrExternalPageLimit
			}
		} else {
			var active bool
			err := tx.QueryRow(ctx, `SELECT local_state='waiting' AND deleted_at IS NULL AND logical_deadline>now()
    FROM external_agent_invocations WHERE tenant_id=$1 AND agent_id=$2 AND initiator_id=$3 AND id=$4 FOR SHARE`,
				sc.Tenant, sc.Agent, sc.Account, f.Invocation).Scan(&active)
			if err != nil {
				return externalNotFound(err)
			}
			if !active {
				return domain.ErrExternalGone
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO external_agent_file_leases
   (id,tenant_id,file_id,owner_id,purpose,expires_at,invocation_id,agent_id,page_session_id,artifact_id,part_index,
   file_value,size,media_type,storage_key,content_hash,write_state,write_lease_until,temporary_copy,created_at)
   VALUES ($1,$2,$3,$4,$5,$6,nullif($7,'')::uuid,$8,nullif($9,''),nullif($10,''),CASE WHEN $5::varchar='output' THEN $11::integer END,
   $12,$13,$14,$15,$16,'planned',now()+interval '120 seconds',true,now())`,
			f.ID, sc.Tenant, f.File, sc.Account, f.Purpose, f.Expires, f.Invocation, sc.Agent, f.Page, f.Artifact, f.Part, f.Value, f.Size, f.Media, f.Key, f.Digest)
		return externalWriteError(err)
	})
}

func (s *Store) CompleteExternalFile(ctx context.Context, sc domain.Scope, f domain.ExternalFile, success bool) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if !success {
			_, err := tx.Exec(ctx, `UPDATE external_agent_file_leases SET write_state='aborted',released_at=now(),cleanup_after=now()
   WHERE id=$1 AND tenant_id=$2 AND owner_id=$3 AND agent_id=$4 AND write_state='planned'`, f.ID, sc.Tenant, sc.Account, sc.Agent)
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE external_agent_file_leases SET write_state='committed',write_lease_until=NULL
   WHERE id=$1 AND tenant_id=$2 AND owner_id=$3 AND agent_id=$4 AND file_id=$5 AND write_state='planned'
   AND released_at IS NULL AND expires_at>now() AND write_lease_until>now()`, f.ID, sc.Tenant, sc.Account, sc.Agent, f.File)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return domain.ErrExternalGone
		}
		_, err = tx.Exec(ctx, `INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,mime_type,created_by,hash,created_by_role)
   VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, f.File, sc.Tenant, f.Storage, f.Key, f.Name, f.Size, f.Extension, f.Media, sc.Account, f.Digest, f.Role)
		return err
	})
}

func (s *Store) ExternalFileAccess(ctx context.Context, sc domain.Scope, kind, resource, file, page string, generation int) (domain.ExternalFile, error) {
	var f domain.ExternalFile
	if uuid.Validate(resource) != nil || kind == "output" && uuid.Validate(file) != nil {
		return f, domain.ErrAgentMissing
	}
	var outputs map[string]any
	err := s.Pool.QueryRow(ctx, `SELECT l.file_id::text,l.page_session_id,h.test_display_generation,
 least(l.expires_at,i.test_expires_at,i.retention_expires_at),j.role,i.outputs
 FROM external_agent_file_leases l
 JOIN upload_files f ON f.id=l.file_id AND f.tenant_id=l.tenant_id AND f.created_by=l.owner_id
 JOIN tenant_account_joins j ON j.tenant_id=l.tenant_id AND j.account_id=l.owner_id AND j.role IN ('owner','admin','editor')
 JOIN external_agent_heads h ON h.tenant_id=l.tenant_id AND h.agent_id=l.agent_id AND h.deleted_at IS NULL
 LEFT JOIN external_agent_invocations i ON i.id=l.invocation_id AND i.tenant_id=l.tenant_id AND i.agent_id=l.agent_id
 AND i.initiator_id=l.owner_id AND i.origin='overview_test'
 WHERE l.tenant_id=$1 AND l.agent_id=$2 AND l.owner_id=$3 AND l.purpose=$4
 AND (($4='input' AND l.id=$5) OR ($4='output' AND l.invocation_id=$5 AND l.file_id=nullif($6,'')::uuid
 AND i.test_generation=h.test_display_generation AND i.local_state='succeeded'))
 AND l.page_session_id=$7 AND l.released_at IS NULL
 AND l.write_state='committed' AND (l.invocation_id IS NULL OR (i.id IS NOT NULL AND i.deleted_at IS NULL))
 AND least(l.expires_at,i.test_expires_at,i.retention_expires_at)>now()
 AND NOT EXISTS(SELECT 1 FROM external_agent_data_tombstones WHERE tenant_id=$1 AND owner_kind='test_page' AND owner_id=$8)
 `, sc.Tenant, sc.Agent, sc.Account, kind, resource, file, page, domain.ExternalDigest(sc.Account+":"+page)).Scan(&f.File, &f.Page, &f.Generation, &f.Expires, &f.Role, &outputs)
	if err != nil {
		return f, externalNotFound(err)
	}
	if generation != 0 && f.Generation != generation {
		return f, domain.ErrExternalConflict
	}
	if kind == "output" && !domain.PublishedExternalFile(outputs, f.File) {
		return f, domain.ErrAgentMissing
	}
	return f, nil
}

func (s *Store) ExternalInput(ctx context.Context, v *domain.ExternalRun, id string) (domain.ExternalFile, error) {
	var f domain.ExternalFile
	if uuid.Validate(id) != nil {
		return f, domain.ErrExternalInput
	}
	if v.Owner.Origin != "overview_test" {
		return s.externalGrantedFile(ctx, v, id)
	}
	err := s.Pool.QueryRow(ctx, `SELECT u.name,u.key,u.size,u.mime_type,coalesce(l.content_hash,'') FROM upload_files u
 JOIN external_agent_file_leases l ON l.tenant_id=u.tenant_id AND l.file_id=u.id AND l.owner_id=u.created_by
 WHERE l.tenant_id=$1 AND l.owner_id=$2 AND l.agent_id=$3 AND l.invocation_id=$4 AND l.file_id=$5
 AND l.write_state='committed' AND l.released_at IS NULL AND l.expires_at>now() AND l.purpose='input'`,
		v.Owner.Tenant, v.Owner.Actor, v.Agent, v.ID, id).Scan(&f.Name, &f.Key, &f.Size, &f.Media, &f.Digest)
	return f, externalNotFound(err)
}

func (s *Store) ReleaseExternalFile(ctx context.Context, sc domain.Scope, id string) error {
	if uuid.Validate(id) != nil {
		return domain.ErrAgentMissing
	}
	_, err := s.Pool.Exec(ctx, `UPDATE external_agent_file_leases SET released_at=now(),cleanup_after=now()
 WHERE tenant_id=$1 AND owner_id=$2 AND agent_id=$3 AND id=$4 AND released_at IS NULL
 AND purpose='input' AND invocation_id IS NULL`, sc.Tenant, sc.Account, sc.Agent, id)
	return err
}

func (s *Store) LeaveExternalPage(ctx context.Context, sc domain.Scope, page string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := externalWriter(ctx, tx, sc, true); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO external_agent_data_tombstones(id,tenant_id,owner_kind,owner_id,deleted_at)
  VALUES (public.uuidv7(),$1,'test_page',$2,now()) ON CONFLICT DO NOTHING`, sc.Tenant, domain.ExternalDigest(sc.Account+":"+page))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE external_agent_file_leases SET released_at=now(),cleanup_after=now()
  WHERE tenant_id=$1 AND owner_id=$2 AND page_session_id=$3 AND released_at IS NULL
  AND ((purpose='input' AND invocation_id IS NULL) OR (purpose='output' AND write_state='planned'))`, sc.Tenant, sc.Account, page)
		return err
	})
}

// File IDs must have been resolved as typed inputs by the host and frozen in
// this invocation's grants. Overview page leases cannot grant workflow access.
func (s *Store) externalGrantedFile(ctx context.Context, v *domain.ExternalRun, id string) (domain.ExternalFile, error) {
	var f domain.ExternalFile
	var kind string
	for _, part := range v.Parts {
		if ref, ok := part["fileRef"].(map[string]any); ok && ref["file_id"] == id {
			kind, _ = ref["kind"].(string)
			break
		}
	}
	if v.Owner.App == nil || (kind != "upload" && kind != "tool" && kind != "datasource") {
		return f, domain.ErrExternalInput
	}
	err := s.Pool.QueryRow(ctx, `WITH src AS (
		SELECT i.tenant_id,i.job_config,i.app_id FROM external_agent_invocations i
		WHERE i.tenant_id=$1 AND i.app_id=$2 AND i.id=$3 AND i.agent_id=$4 AND i.initiator_id=$5
		 AND i.deleted_at IS NULL AND i.local_state='waiting' AND i.origin<>'overview_test'
	)
	SELECT u.name,u.key,u.size,u.mime_type FROM src i JOIN upload_files u ON u.tenant_id=i.tenant_id AND u.id=$6::text::uuid
	 WHERE $7::text<>'tool' AND (i.job_config->'granted_upload_file_ids') ? $6::text
	  AND NOT EXISTS(SELECT FROM external_agent_file_leases l LEFT JOIN external_agent_invocations p ON p.id=l.invocation_id AND p.tenant_id=l.tenant_id
	   WHERE l.tenant_id=u.tenant_id AND l.file_id=u.id AND (l.purpose='input' OR l.write_state<>'committed' OR l.released_at IS NOT NULL
	   OR l.expires_at<=now() OR p.origin='overview_test' OR p.app_id IS DISTINCT FROM i.app_id OR p.deleted_at IS NOT NULL))
	UNION ALL
	SELECT u.name,u.file_key,u.size,u.mimetype FROM src i JOIN tool_files u ON u.tenant_id=i.tenant_id AND u.id=$6::text::uuid
	 WHERE $7::text='tool' AND (i.job_config->'granted_tool_file_ids') ? $6::text`,
		v.Owner.Tenant, *v.Owner.App, v.ID, v.Agent, v.Owner.Actor, id, kind).Scan(&f.Name, &f.Key, &f.Size, &f.Media)
	return f, externalNotFound(err)
}
