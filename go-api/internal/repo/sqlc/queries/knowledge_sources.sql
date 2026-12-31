-- name: SourceCredentials :many
-- The 1.21.1 transformation command stored Jina keys as integration_secret.
-- Project the plugin's declared field before masking, dispatch or editing.
SELECT c.id::text AS id,
       (CASE WHEN c.plugin_id='langgenius/jina_datasource' AND c.provider='jinareader' AND c.auth_type='api-key'
              AND jsonb_exists(c.encrypted_credentials,'integration_secret')
        THEN (c.encrypted_credentials-'integration_secret') ||
             jsonb_build_object('api_key',coalesce(c.encrypted_credentials->'api_key',c.encrypted_credentials->'integration_secret'))
        ELSE c.encrypted_credentials END)::text AS sealed, c.auth_type, c.expires_at,
       coalesce(c.user_id::text,'')::text AS owner, c.name,c.avatar_url,c.visibility,c.is_default,c.updated_at
FROM datasource_providers c
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.plugin_id=sqlc.arg(plugin) AND c.provider=sqlc.arg(provider)
  AND (sqlc.arg(selected)::text='' OR c.id=nullif(sqlc.arg(selected)::text,'')::uuid)
  AND (sqlc.arg(stored)::boolean OR c.user_id IS NULL OR c.visibility='all_team_members'
       OR c.user_id::text=sqlc.arg(actor)::text
       OR (c.visibility='partial_members' AND EXISTS (
          SELECT 1 FROM credential_permissions p WHERE p.tenant_id=c.tenant_id AND p.credential_id=c.id
          AND p.credential_type='datasource_provider' AND p.account_id::text=sqlc.arg(actor)::text AND p.has_permission)))
ORDER BY c.is_default DESC,c.created_at,c.id LIMIT CASE WHEN sqlc.arg(preferred)::boolean THEN 1 ELSE NULL END;

-- name: BoundNotionDocuments :many
SELECT id::text AS id, coalesce(data_source_info,'')::text AS source
FROM documents WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND enabled AND data_source_type='notion_import' ORDER BY id;

-- name: LockNotionDocuments :many
SELECT id::text AS id, coalesce(data_source_info,'')::text AS source
FROM documents WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND enabled AND data_source_type='notion_import' ORDER BY id FOR UPDATE;

-- name: LockSyncSources :many
SELECT d.id::text AS id, d.data_source_type, coalesce(d.data_source_info,'')::text AS source,
       d.archived, d.indexing_status, d.completed_at,
       EXISTS (SELECT 1 FROM go_knowledge_jobs q WHERE q.tenant_id=d.tenant_id AND q.dataset_id=d.dataset_id
            AND q.document_id=d.id AND q.kind='ingest' AND q.completed_at IS NULL AND q.details->>'sync'=d.data_source_type) AS syncing
FROM documents d WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
 AND (d.id=nullif(sqlc.arg(document)::text,'')::uuid
   OR (sqlc.arg(document)::text='' AND d.enabled AND NOT d.archived AND d.data_source_type='notion_import'))
ORDER BY d.id FOR UPDATE OF d;

-- name: StartDocumentSync :exec
UPDATE documents SET data_source_info=sqlc.arg(info)::text,indexing_status='waiting',error=NULL,updated_at=now(),
 completed_at=CASE WHEN sqlc.arg(clear_completed)::boolean THEN NULL ELSE completed_at END
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND id=sqlc.arg(document)::text::uuid;

-- name: ReadIndexSource :one
SELECT d.id::text AS id,d.created_by::text AS actor, d.batch,d.data_source_type,coalesce(d.data_source_info,'')::text AS source,
 d.indexing_status,d.enabled,d.archived,d.completed_at,coalesce(d.is_paused,false)::boolean AS paused,
 d.doc_form,coalesce(d.doc_language,'English')::text AS language,coalesce(d.need_summary,false)::boolean AS need_summary,
 coalesce(d.dataset_process_rule_id::text,'')::text AS rule_id,
 coalesce(r.mode,'')::text AS rule_mode,coalesce(r.rules,'')::text AS rule_data,
 k.summary_index_setting,coalesce(k.indexing_technique,'economy')::text AS technique,
 coalesce(k.embedding_model,'')::text AS model,coalesce(k.embedding_model_provider,'')::text AS model_provider
FROM documents d JOIN datasets k ON k.id=d.dataset_id AND k.tenant_id=d.tenant_id
LEFT JOIN dataset_process_rules r ON r.id=d.dataset_process_rule_id AND r.dataset_id=d.dataset_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
 AND (d.id=nullif(sqlc.arg(document)::text,'')::uuid OR (sqlc.arg(document)::text='' AND d.batch=sqlc.arg(batch)::text))
ORDER BY d.position,d.id LIMIT 1;
