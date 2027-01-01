package repo

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

const externalIcon = `SELECT EXISTS (SELECT 1 FROM upload_files f WHERE f.tenant_id=$1 AND f.id=$2 AND f.mime_type LIKE 'image/%'
 AND NOT EXISTS (SELECT 1 FROM external_agent_file_leases l WHERE l.tenant_id=f.tenant_id
 AND l.file_id=f.id AND (l.temporary_copy OR l.purpose='output')))`

func (s *Store) ExternalIcon(ctx context.Context, tenant, id string) (bool, error) {
	if uuid.Validate(id) != nil {
		return false, nil
	}
	var valid bool
	err := s.Pool.QueryRow(ctx, externalIcon, tenant, id).Scan(&valid)
	return valid, err
}

func validateExternalIcon(ctx context.Context, tx pgx.Tx, tenant string, info map[string]any) error {
	if info["icon_type"] != "image" {
		return nil
	}
	id, _ := info["icon"].(string)
	if uuid.Validate(id) != nil {
		return domain.ErrExternalInput
	}
	var valid bool
	if err := tx.QueryRow(ctx, externalIcon, tenant, id).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return domain.ErrExternalInput
	}
	return nil
}

func createExternal(ctx context.Context, tx pgx.Tx, sc domain.Scope, m map[string]any, p domain.ExternalProof, revision string) error {
	if err := validateExternalIcon(ctx, tx, sc.Tenant, m); err != nil {
		return err
	}
	name := p.Card["name"]
	if value, ok := m["name"]; ok {
		name = value
	}
	description := p.Card["description"]
	if value, ok := m["description"]; ok {
		description = value
	}
	if err := domain.ValidateExternalMetadata(map[string]any{"name": name, "description": description}); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO agents(id,tenant_id,name,description,role,icon_type,icon,icon_background,
 agent_kind,scope,source,created_by,updated_by) VALUES($1,$2,$3,coalesce($4,''),coalesce($5,''),$6,$7,$8,
 'external_a2a','roster','roster',$9,$9)`, sc.Agent, sc.Tenant, name, description, m["role"], m["icon_type"], m["icon"], m["icon_background"], sc.Account)
	if err != nil {
		return err
	}
	keys := slices.Sorted(maps.Keys(m))
	if keys == nil {
		keys = []string{}
	}
	_, err = tx.Exec(ctx, `INSERT INTO external_agent_heads(agent_id,tenant_id,active_connection_revision_id,enabled,tracing_enabled,
 metadata_revision,row_version,test_display_generation,overrides,created_at,updated_at) VALUES($1,$2,$3,true,false,1,1,1,$4,now(),now())`, sc.Agent, sc.Tenant, revision, keys)
	return err
}

func reconnectExternal(ctx context.Context, tx pgx.Tx, sc domain.Scope, p domain.ExternalProof, rev string) error {
	_, err := tx.Exec(ctx, `WITH changed AS (
 UPDATE external_agent_heads h SET active_connection_revision_id=$3,row_version=row_version+1,
 test_display_generation=test_display_generation+1,updated_at=now(),tracing_enabled=tracing_enabled AND $4,
 metadata_revision=metadata_revision+CASE WHEN NOT (h.overrides ? 'description') AND g.description<>$5 THEN 1 ELSE 0 END
 FROM agents g WHERE h.tenant_id=$1 AND h.agent_id=$2 AND h.tenant_id=g.tenant_id AND g.id=h.agent_id
 RETURNING h.overrides)
 UPDATE agents SET updated_at=now(),updated_by=$6,
 description=CASE WHEN changed.overrides ? 'description' THEN description ELSE $5 END
 FROM changed WHERE tenant_id=$1 AND id=$2`, sc.Tenant, sc.Agent, rev, p.Capabilities["traceability_supported"] == true, p.Card["description"], sc.Account)
	return err
}

func (s *Store) CommitExternal(ctx context.Context, sc domain.Scope, v domain.ExternalSave) (domain.View, error) {
	kind := "create"
	if v.Metadata == nil {
		v.Metadata = map[string]any{}
	}
	body := map[string]any{"verification": v.Verification, "metadata": v.Metadata}
	if sc.Agent != "" {
		kind = "connection"
		body = map[string]any{"verification": v.Verification, "expected": v.Expected, "agent": sc.Agent}
	}
	fingerprint, err := domain.ExternalFingerprint(body, false)
	if err != nil {
		return nil, err
	}
	var result domain.View
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := externalWriter(ctx, tx, sc, false); err != nil {
			return err
		}
		// Replay a receipt before reading the single-use proof or comparing current
		// revisions. A successful retry remains valid after another edit.
		var saved string
		err := tx.QueryRow(ctx, `SELECT fingerprint,jsonb_build_object('id',id,'kind',kind,'resource_id',resource_id,'result',result)
  FROM external_agent_operations WHERE tenant_id=$1 AND actor_id=$2 AND kind=$3 AND idempotency_key=$4`,
			sc.Tenant, sc.Account, kind, v.Key).Scan(&saved, &result)
		if err == nil {
			if saved != fingerprint {
				return domain.ErrExternalConflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var old string
		if sc.Agent != "" {
			var current string
			err = tx.QueryRow(ctx, `SELECT r.id::text,r.fingerprint`+externalJoin+`
    JOIN external_agent_connection_revisions r ON r.tenant_id=h.tenant_id AND r.agent_id=g.id AND r.id=h.active_connection_revision_id
    WHERE `+activeExternal+` AND g.id=$2 FOR UPDATE OF g,h`, sc.Tenant, sc.Agent).Scan(&current, &old)
			if err != nil {
				return externalNotFound(err)
			}
			if current != v.Expected {
				return domain.ErrExternalConflict
			}
		}
		proof, err := consumeExternalProof(ctx, tx, sc, v)
		if err != nil {
			return err
		}
		changed := kind == "create" || old != proof.Fingerprint
		if changed {
			rev := uuid.NewString()
			if kind == "create" {
				sc.Agent = uuid.NewString()
				err = createExternal(ctx, tx, sc, v.Metadata, proof, rev)
			} else {
				err = reconnectExternal(ctx, tx, sc, proof, rev)
			}
			if err != nil {
				return err
			}
			if err = saveExternalRevision(ctx, tx, sc, rev, proof); err != nil {
				return err
			}
		}
		return tx.QueryRow(ctx, `INSERT INTO external_agent_operations
  (id,tenant_id,actor_id,kind,idempotency_key,fingerprint,resource_id,result,created_at)
  SELECT public.uuidv7(),tenant_id,$2,$3,$4,$5,agent_id,
  jsonb_build_object('agent_id',agent_id,'connection_revision_id',active_connection_revision_id,
  'metadata_revision',metadata_revision,'test_display_generation',test_display_generation,'changed',$7::boolean),now()
  FROM external_agent_heads WHERE tenant_id=$1 AND agent_id=$6
  RETURNING jsonb_build_object('id',id,'kind',kind,'resource_id',resource_id,'result',result)`,
			sc.Tenant, sc.Account, kind, v.Key, fingerprint, sc.Agent, changed).Scan(&result)
	})
	return result, externalWriteError(err)
}

func (s *Store) ChangeExternal(ctx context.Context, sc domain.Scope, change domain.ExternalChange) error {
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := externalWriter(ctx, tx, sc, false); err != nil {
			return err
		}
		if change.Kind == "delete" {
			return archiveExternal(ctx, tx, sc)
		}
		var info domain.View
		var traceable bool
		err := tx.QueryRow(ctx, `SELECT `+externalAsset+`,coalesce(r.capabilities->'traceability_supported'='true'::jsonb,false)`+externalJoin+`
  JOIN external_agent_connection_revisions r ON r.agent_id=g.id AND r.tenant_id=g.tenant_id AND r.id=h.active_connection_revision_id
  WHERE `+activeExternal+` AND g.id=$2 FOR UPDATE OF g,h`, sc.Tenant, sc.Agent).Scan(&info, &traceable)
		if err != nil {
			return externalNotFound(err)
		}
		switch change.Kind {
		case "info":
			if info["metadata_revision"] != float64(change.Revision) {
				return domain.ErrExternalConflict
			}
			overrides := map[string]bool{}
			values, _ := info["overrides"].([]any)
			for _, k := range values {
				if name, ok := k.(string); ok {
					overrides[name] = true
				}
			}
			changed := false
			for k, value := range change.Changes {
				if value == nil && (k == "role" || k == "description") {
					value = ""
				}
				if value != info[k] {
					info[k] = value
					overrides[k] = true
					changed = true
				}
			}
			if err = validateExternalIcon(ctx, tx, sc.Tenant, info); err != nil {
				return err
			}
			if !changed {
				return nil
			}
			_, err = tx.Exec(ctx, `UPDATE external_agent_heads SET overrides=$3,metadata_revision=metadata_revision+1,
    row_version=row_version+1,test_display_generation=test_display_generation+1,updated_at=now()
    WHERE tenant_id=$1 AND agent_id=$2`, sc.Tenant, sc.Agent, slices.Sorted(maps.Keys(overrides)))
		case "enabled", "tracing":
			if change.Kind == "tracing" && change.Enabled && !traceable {
				return domain.ErrExternalInput
			}
			key := "enabled"
			if change.Kind == "tracing" {
				key = "tracing_enabled"
			}
			if info[key] == change.Enabled {
				return nil
			}
			info[key] = change.Enabled
			_, err = tx.Exec(ctx, `UPDATE external_agent_heads SET enabled=$3,tracing_enabled=$4,
    row_version=row_version+1,updated_at=now() WHERE tenant_id=$1 AND agent_id=$2`, sc.Tenant, sc.Agent,
				info["enabled"], info["tracing_enabled"])
		default:
			return domain.ErrExternalInput
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE agents SET name=$3,description=$4,role=$5,icon_type=$6,icon=$7,icon_background=$8,
  updated_by=$9,updated_at=now() WHERE tenant_id=$1 AND id=$2 AND agent_kind='external_a2a'`, sc.Tenant, sc.Agent,
			info["name"], info["description"], info["role"], info["icon_type"], info["icon"], info["icon_background"], sc.Account)
		return err
	})
	return externalWriteError(err)
}

func archiveExternal(ctx context.Context, tx pgx.Tx, sc domain.Scope) error {
	var archived bool
	err := tx.QueryRow(ctx, `SELECT h.deleted_at IS NOT NULL`+externalJoin+`
 WHERE g.tenant_id=$1 AND g.id=$2 AND g.agent_kind='external_a2a' FOR UPDATE OF g,h`, sc.Tenant, sc.Agent).Scan(&archived)
	if err != nil {
		return externalNotFound(err)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM tag_bindings b USING tags t WHERE b.tenant_id=$1 AND b.target_id=$2
 AND t.tenant_id=b.tenant_id AND t.id=b.tag_id AND t.type='agent'`, sc.Tenant, sc.Agent); err != nil || archived {
		return err
	}
	_, err = tx.Exec(ctx, `WITH h AS (UPDATE external_agent_heads SET enabled=false,deleted_at=now(),row_version=row_version+1,updated_at=now()
 WHERE tenant_id=$1 AND agent_id=$2 RETURNING agent_id)
 UPDATE agents SET status='archived',archived_by=$3,archived_at=now() FROM h WHERE id=h.agent_id AND tenant_id=$1`, sc.Tenant, sc.Agent, sc.Account)
	return err
}
