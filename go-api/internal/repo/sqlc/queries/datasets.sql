-- name: DatasetPage :one
WITH visible AS (
    SELECT d.id,d.created_at FROM datasets d
    WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid
      AND (sqlc.arg(keyword)::text='' OR strpos(lower(d.name),lower(sqlc.arg(keyword)::text))>0)
      AND (cardinality(sqlc.arg(ids)::text[])=0 OR d.id::text=ANY(sqlc.arg(ids)::text[]))
      AND (cardinality(sqlc.arg(creators)::text[])=0 OR d.created_by::text=ANY(sqlc.arg(creators)::text[]))
      AND (cardinality(sqlc.arg(tags)::text[])=0 OR EXISTS(
          SELECT 1 FROM tag_bindings b JOIN tags t ON t.id=b.tag_id AND t.tenant_id=b.tenant_id
          WHERE b.target_id=d.id AND b.tenant_id=d.tenant_id AND t.type='knowledge' AND t.id::text=ANY(sqlc.arg(tags)::text[])))
      AND CASE
        WHEN sqlc.arg(service)::boolean THEN NOT sqlc.arg(restricted)::boolean OR d.id::text=ANY(sqlc.arg(grants)::text[])
        WHEN sqlc.arg(rbac)::boolean THEN
           sqlc.arg(preview)::boolean OR d.id::text=ANY(sqlc.arg(grants)::text[])
           OR (sqlc.arg(include_own)::boolean AND d.maintainer=sqlc.arg(account)::text::uuid)
        WHEN sqlc.arg(actor_role)::text='owner' AND sqlc.arg(include_all)::boolean THEN true
        ELSE (sqlc.arg(actor_role)::text<>'dataset_operator' AND
              (d.permission='all_team_members' OR (d.permission='only_me' AND d.maintainer=sqlc.arg(account)::text::uuid)))
          OR ((sqlc.arg(actor_role)::text='dataset_operator' OR d.permission='partial_members') AND EXISTS(
             SELECT 1 FROM dataset_permissions p WHERE p.tenant_id=d.tenant_id AND p.dataset_id=d.id
             AND p.account_id=sqlc.arg(account)::text::uuid AND p.has_permission))
      END
)
SELECT (SELECT count(*) FROM visible)::bigint AS total,
       ARRAY(SELECT id::text FROM visible ORDER BY created_at DESC,id DESC
             LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::bigint)::text[] AS results;

-- name: DatasetViews :many
SELECT d.id::text AS id,d.name,d.description,d.provider,d.permission,d.data_source_type,d.indexing_technique,d.keyword_number,
    d.created_by::text AS created_by,u.name AS author_name,d.created_at,coalesce(d.updated_by::text,'')::text AS updated_by,d.updated_at,
    d.embedding_model,d.embedding_model_provider,d.retrieval_model,d.summary_index_setting,d.built_in_field_enabled,
    coalesce(d.pipeline_id::text,'')::text AS pipeline_id,d.runtime_mode,d.chunk_structure,d.icon_info,d.enable_api,d.is_multimodal,coalesce(d.maintainer::text,'')::text AS maintainer,
    (SELECT count(*) FROM app_dataset_joins j JOIN apps a ON a.id=j.app_id AND a.tenant_id=d.tenant_id WHERE j.dataset_id=d.id)::bigint AS app_count,
    (SELECT count(*) FROM documents doc WHERE doc.tenant_id=d.tenant_id AND doc.dataset_id=d.id)::bigint AS document_count,
    (SELECT coalesce(sum(doc.word_count),0) FROM documents doc WHERE doc.tenant_id=d.tenant_id AND doc.dataset_id=d.id)::bigint AS word_count,
    (SELECT count(*) FROM documents doc WHERE doc.tenant_id=d.tenant_id AND doc.dataset_id=d.id AND doc.enabled
       AND NOT doc.archived AND doc.indexing_status='completed')::bigint AS available,
    coalesce(d.chunk_structure,(SELECT doc.doc_form FROM documents doc WHERE doc.tenant_id=d.tenant_id
       AND doc.dataset_id=d.id ORDER BY doc.created_at,doc.id LIMIT 1),'')::text AS doc_form,
    ARRAY(SELECT p.account_id::text FROM dataset_permissions p WHERE p.tenant_id=d.tenant_id AND p.dataset_id=d.id
       AND p.has_permission ORDER BY p.created_at,p.id)::text[] AS members,
    coalesce((SELECT jsonb_agg(jsonb_build_object('id',t.id,'name',t.name,'type',t.type) ORDER BY t.created_at,t.id)
       FROM tags t JOIN tag_bindings b ON b.tag_id=t.id AND b.tenant_id=t.tenant_id
       WHERE t.type='knowledge' AND b.tenant_id=d.tenant_id AND b.target_id=d.id),'[]')::jsonb AS tags,
    coalesce((SELECT jsonb_agg(jsonb_build_object('id',m.id,'name',m.name,'type',m.type) ORDER BY m.created_at,m.id)
       FROM dataset_metadatas m WHERE m.tenant_id=d.tenant_id AND m.dataset_id=d.id),'[]')::jsonb AS metadata,
    coalesce((SELECT jsonb_build_object('external_knowledge_id',b.external_knowledge_id,
            'external_knowledge_api_id',e.id,'external_knowledge_api_name',e.name,'external_knowledge_api_endpoint',e.settings::jsonb->>'endpoint')
       FROM external_knowledge_bindings b JOIN external_knowledge_apis e ON e.id=b.external_knowledge_api_id AND e.tenant_id=b.tenant_id
       WHERE b.tenant_id=d.tenant_id AND b.dataset_id=d.id AND d.provider='external' LIMIT 1),'{}')::jsonb AS external
FROM datasets d LEFT JOIN accounts u ON u.id=d.created_by
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id::text=ANY(sqlc.arg(ids)::text[])
ORDER BY array_position(sqlc.arg(ids)::text[],d.id::text);

-- name: DatasetNameTaken :one
SELECT EXISTS(SELECT 1 FROM datasets d WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.name=sqlc.arg(name)
AND d.id::text<>sqlc.arg(exclude_id)::text) AS taken;

-- name: InsertDataset :one
INSERT INTO datasets(tenant_id,name,description,provider,permission,indexing_technique,created_by,updated_by,maintainer,
    embedding_model,embedding_model_provider,retrieval_model,summary_index_setting,is_multimodal,icon_info)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(config)::jsonb->>'name',coalesce(sqlc.arg(config)::jsonb->>'description',''),
    sqlc.arg(config)::jsonb->>'provider',sqlc.arg(config)::jsonb->>'permission',sqlc.arg(config)::jsonb->>'indexing_technique',
    sqlc.arg(account)::text::uuid,sqlc.arg(account)::text::uuid,sqlc.arg(account)::text::uuid,
    sqlc.arg(config)::jsonb->>'embedding_model',sqlc.arg(config)::jsonb->>'embedding_model_provider',sqlc.arg(config)::jsonb->'retrieval_model',
    sqlc.arg(config)::jsonb->'summary_index_setting',coalesce((sqlc.arg(config)::jsonb->>'is_multimodal')::boolean,false),sqlc.arg(config)::jsonb->'icon_info')
RETURNING id::text;

-- name: PatchDataset :exec
UPDATE datasets SET name=coalesce(sqlc.arg(config)::jsonb->>'name',name),
    description=coalesce(sqlc.arg(config)::jsonb->>'description',description),
    permission=coalesce(sqlc.arg(config)::jsonb->>'permission',permission),
    indexing_technique=coalesce(sqlc.arg(config)::jsonb->>'indexing_technique',indexing_technique),
    embedding_model=CASE WHEN sqlc.arg(config)::jsonb->>'indexing_technique'='economy' THEN NULL ELSE coalesce(sqlc.arg(config)::jsonb->>'embedding_model',embedding_model) END,
    embedding_model_provider=CASE WHEN sqlc.arg(config)::jsonb->>'indexing_technique'='economy' THEN NULL ELSE coalesce(sqlc.arg(config)::jsonb->>'embedding_model_provider',embedding_model_provider) END,
    collection_binding_id=CASE WHEN sqlc.arg(rebind)::boolean THEN NULL ELSE collection_binding_id END,
    index_struct=CASE WHEN sqlc.arg(rebind)::boolean THEN NULL ELSE index_struct END,
    retrieval_model=coalesce(sqlc.arg(config)::jsonb->'retrieval_model',retrieval_model),
    summary_index_setting=coalesce(sqlc.arg(config)::jsonb->'summary_index_setting',summary_index_setting),
    is_multimodal=coalesce((sqlc.arg(config)::jsonb->>'is_multimodal')::boolean,is_multimodal),
    icon_info=coalesce(sqlc.arg(config)::jsonb->'icon_info',icon_info),
    updated_by=sqlc.arg(account)::text::uuid,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(dataset)::text::uuid;

-- name: ClearDatasetMembers :exec
DELETE FROM dataset_permissions WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid;

-- name: AddDatasetMembers :execrows
INSERT INTO dataset_permissions(tenant_id,dataset_id,account_id)
SELECT j.tenant_id,sqlc.arg(dataset)::text::uuid,j.account_id FROM tenant_account_joins j
WHERE j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.account_id::text=ANY(sqlc.arg(members)::text[]);

-- name: BindExternalDataset :execrows
INSERT INTO external_knowledge_bindings(id,tenant_id,dataset_id,external_knowledge_api_id,external_knowledge_id,created_by)
SELECT sqlc.arg(binding)::text::uuid,e.tenant_id,sqlc.arg(dataset)::text::uuid,e.id,sqlc.arg(external_id),sqlc.arg(account)::text::uuid
FROM external_knowledge_apis e WHERE e.tenant_id=sqlc.arg(tenant)::text::uuid AND e.id=sqlc.arg(api)::text::uuid FOR SHARE;

-- name: UnbindExternalDataset :exec
DELETE FROM external_knowledge_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid;

-- name: LockKnowledgeCollection :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(scope)::text,0));

-- name: KnowledgeCollection :one
SELECT id::text AS id FROM dataset_collection_bindings
WHERE provider_name=sqlc.arg(provider) AND model_name=sqlc.arg(model) AND type='dataset'
ORDER BY created_at,id LIMIT 1;

-- name: InsertKnowledgeCollection :one
INSERT INTO dataset_collection_bindings(provider_name,model_name,collection_name,type)
VALUES(sqlc.arg(provider),sqlc.arg(model),sqlc.arg(collection),'dataset') RETURNING id::text;

-- name: LinkKnowledgeCollection :exec
UPDATE datasets SET collection_binding_id=sqlc.arg(binding)::text::uuid
WHERE id=sqlc.arg(dataset)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid AND collection_binding_id IS NULL;

-- name: DatasetIndexSettingsChanged :many
UPDATE documents SET indexing_status='indexing',error=NULL,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND enabled AND NOT archived
 AND NOT coalesce(is_paused,false) AND indexing_status='completed'
RETURNING id::text AS id,batch;

-- name: FinishDatasetRebuild :execrows
UPDATE documents SET indexing_status='completed',completed_at=clock_timestamp(),error=NULL,updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND id=sqlc.arg(document)::text::uuid AND batch=sqlc.arg(batch)::text AND indexing_status='indexing';

-- name: DatasetIconExists :one
SELECT EXISTS(SELECT 1 FROM upload_files f WHERE f.tenant_id=sqlc.arg(tenant)::text::uuid AND f.id::text=sqlc.arg(file_id)::text FOR SHARE) AS present;

-- name: RemoveDataset :execrows
WITH owner AS (SELECT d.id,d.tenant_id FROM datasets d WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id=sqlc.arg(dataset)::text::uuid),
grants AS (
    DELETE FROM resource_access_tokens_relation r USING resource_access_tokens k,owner d
    WHERE k.tenant_id=d.tenant_id AND r.token_id=k.id AND r.dataset_id=d.id AND r.resource_type='knowledge'
), labels AS (
    DELETE FROM tag_bindings b USING tags t,owner d WHERE t.tenant_id=d.tenant_id AND t.type='knowledge'
    AND b.tenant_id=t.tenant_id AND b.tag_id=t.id AND b.target_id=d.id
),
remove_dataset_permissions AS (
    DELETE FROM dataset_permissions o USING owner d WHERE o.dataset_id=d.id AND o.tenant_id=d.tenant_id
),
remove_external_knowledge_bindings AS (
    DELETE FROM external_knowledge_bindings o USING owner d WHERE o.dataset_id=d.id AND o.tenant_id=d.tenant_id
),
remove_dataset_metadata_bindings AS (
    DELETE FROM dataset_metadata_bindings o USING owner d WHERE o.dataset_id=d.id AND o.tenant_id=d.tenant_id
),
remove_dataset_metadatas AS (
    DELETE FROM dataset_metadatas o USING owner d WHERE o.dataset_id=d.id AND o.tenant_id=d.tenant_id
),
remove_segment_attachment_bindings AS (
    DELETE FROM segment_attachment_bindings o USING owner d WHERE o.dataset_id=d.id AND o.tenant_id=d.tenant_id
),
remove_child_chunks AS (
    DELETE FROM child_chunks o USING owner d WHERE o.dataset_id=d.id AND o.tenant_id=d.tenant_id
),
remove_document_segments AS (
    DELETE FROM document_segments o USING owner d WHERE o.dataset_id=d.id AND o.tenant_id=d.tenant_id
),
remove_documents AS (
    DELETE FROM documents o USING owner d WHERE o.dataset_id=d.id AND o.tenant_id=d.tenant_id
),
remove_document_segment_summaries AS (
    DELETE FROM document_segment_summaries o USING owner d WHERE o.dataset_id=d.id
),
remove_dataset_queries AS (
    DELETE FROM dataset_queries o USING owner d WHERE o.dataset_id=d.id
),
remove_dataset_process_rules AS (
    DELETE FROM dataset_process_rules o USING owner d WHERE o.dataset_id=d.id
),
remove_dataset_keyword_tables AS (
    DELETE FROM dataset_keyword_tables o USING owner d WHERE o.dataset_id=d.id
)
DELETE FROM datasets d USING owner o WHERE o.id=d.id AND o.tenant_id=d.tenant_id;

-- name: GrantedKnowledgeTags :many
SELECT t.id::text AS id,t.name,(count(b.id)+(SELECT count(*) FROM knowledge_fs_space_tag_bindings k
      WHERE k.tenant_id=t.tenant_id AND k.tag_id=t.id))::text AS binding_count
FROM tags t JOIN tag_bindings b ON t.id=b.tag_id AND t.tenant_id=b.tenant_id
JOIN datasets d ON d.id=b.target_id AND d.tenant_id=t.tenant_id
WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.type='knowledge' AND d.id::text=ANY(sqlc.arg(grants)::text[])
GROUP BY t.id,t.name,t.tenant_id,t.created_at ORDER BY t.created_at DESC,t.id DESC;

-- name: DatasetQueryCount :one
SELECT count(*) FROM dataset_queries q JOIN datasets d ON q.dataset_id=d.id
WHERE d.id=sqlc.arg(dataset)::text::uuid AND d.tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: DatasetQueryHistory :many
SELECT q.id::text AS id,q.content,q.source,coalesce(q.source_app_id::text,'')::text AS app,
    q.created_by_role,q.created_by::text AS actor,q.created_at
FROM dataset_queries q JOIN datasets d ON q.dataset_id=d.id
WHERE d.id=sqlc.arg(dataset)::text::uuid AND d.tenant_id=sqlc.arg(tenant)::text::uuid
ORDER BY q.created_at DESC,q.id DESC LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::bigint;

-- name: KnowledgeFileViews :many
SELECT f.id::text AS id,f.name,f.size,f.extension,coalesce(f.mime_type,'')::text AS mime_type,f.source_url
FROM upload_files f WHERE f.tenant_id=sqlc.arg(tenant)::text::uuid AND f.id::text=ANY(sqlc.arg(files)::text[]);

-- name: DatasetApps :many
SELECT a.id::text AS id,a.name,a.description,a.mode,a.icon_type,a.icon_background,a.icon
FROM apps a JOIN app_dataset_joins j ON j.app_id=a.id JOIN datasets d ON d.id=j.dataset_id AND d.tenant_id=a.tenant_id
WHERE d.id=sqlc.arg(dataset)::text::uuid AND d.tenant_id=sqlc.arg(tenant)::text::uuid ORDER BY j.created_at DESC;

-- name: WorkspaceDatasetIDs :many
SELECT id::text FROM datasets WHERE tenant_id=sqlc.arg(tenant)::text::uuid ORDER BY id;

-- name: LockCleanupWorkspace :one
-- The administrative request also cleans workspaces already archived.
SELECT id::text FROM tenants WHERE id=sqlc.arg(tenant)::text::uuid FOR UPDATE;
