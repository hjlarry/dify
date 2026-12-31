-- name: LatestProcessRuleID :one
SELECT r.id::text FROM dataset_process_rules r JOIN datasets d ON d.id=r.dataset_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id=sqlc.arg(dataset)::text::uuid ORDER BY r.created_at DESC,r.id DESC LIMIT 1;

-- name: AddProcessRule :one
INSERT INTO dataset_process_rules(dataset_id,mode,rules,created_by,created_at)
VALUES(sqlc.arg(dataset)::text::uuid,sqlc.arg(mode),sqlc.arg(rules),sqlc.arg(actor)::text::uuid,clock_timestamp()) RETURNING id::text;

-- name: InitializeKnowledgeSource :exec
UPDATE datasets SET data_source_type=coalesce(nullif(data_source_type,''),nullif(sqlc.arg(source)::text,'')),
  indexing_technique=coalesce(nullif(indexing_technique,''),sqlc.arg(config)::jsonb->>'indexing_technique'),
  embedding_model=coalesce(nullif(embedding_model,''),sqlc.arg(config)::jsonb->>'embedding_model'),
  embedding_model_provider=coalesce(nullif(embedding_model_provider,''),sqlc.arg(config)::jsonb->>'embedding_model_provider'),
  retrieval_model=coalesce(retrieval_model,sqlc.arg(config)::jsonb->'retrieval_model')
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(dataset)::text::uuid;

-- name: DocumentOwnerForFile :one
SELECT d.created_by::text FROM datasets d JOIN tenant_account_joins j ON j.tenant_id=d.tenant_id AND j.account_id=d.created_by
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id=sqlc.arg(dataset)::text::uuid LIMIT 1;

-- name: TenantDocumentCount :one
SELECT count(*) FROM documents WHERE tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: NextDocumentPosition :one
SELECT (coalesce(max(position),0)+1)::int FROM documents WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid;

-- name: ImportDocument :one
INSERT INTO documents(tenant_id,dataset_id,position,data_source_type,data_source_info,dataset_process_rule_id,batch,name,
    created_from,created_by,doc_form,doc_language,need_summary,created_at,updated_at)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(dataset)::text::uuid,sqlc.arg(position),sqlc.arg(source),sqlc.arg(info),sqlc.arg(rule_id)::text::uuid,
    sqlc.arg(batch),sqlc.arg(name),sqlc.arg(origin),sqlc.arg(actor)::text::uuid,sqlc.arg(form),sqlc.arg(language),sqlc.arg(summary)::boolean,now(),now())
RETURNING id::text;

-- name: LockImportDocument :one
SELECT id::text AS id,name,batch,data_source_type,coalesce(data_source_info,'')::text AS source,
      indexing_status,enabled,archived,doc_form,is_paused,coalesce(dataset_process_rule_id::text,'')::text AS rule_id
FROM documents WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid
 AND CASE WHEN sqlc.arg(document)::text<>'' THEN id=nullif(sqlc.arg(document)::text,'')::uuid
     ELSE data_source_type='upload_file' AND enabled AND name=sqlc.arg(name)::text END
ORDER BY position DESC,id LIMIT 1 FOR UPDATE;

-- name: ReplaceDocument :exec
UPDATE documents SET name=sqlc.arg(name),data_source_type=sqlc.arg(source),data_source_info=sqlc.arg(info),
    dataset_process_rule_id=coalesce(nullif(sqlc.arg(rule_id)::text,'')::uuid,dataset_process_rule_id),batch=sqlc.arg(batch),
    created_from=sqlc.arg(origin),doc_language=sqlc.arg(language),doc_form=sqlc.arg(form),
    indexing_status='waiting',error=NULL,completed_at=NULL,processing_started_at=NULL,parsing_completed_at=NULL,
    cleaning_completed_at=NULL,splitting_completed_at=NULL,stopped_at=NULL,updated_at=clock_timestamp()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(document)::text::uuid;

-- name: InvalidateDocumentSegments :exec
UPDATE document_segments SET status='re_segment',updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid;

-- name: RenameDocument :one
UPDATE documents d SET name=sqlc.arg(name)::text,updated_at=clock_timestamp(),
    doc_metadata=CASE WHEN k.built_in_field_enabled
        THEN coalesce(d.doc_metadata,'{}'::jsonb) || jsonb_build_object('document_name',sqlc.arg(name)::text)
        ELSE d.doc_metadata END
FROM datasets k
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
    AND k.tenant_id=d.tenant_id AND k.id=d.dataset_id AND d.id=sqlc.arg(document)::text::uuid
RETURNING d.data_source_type,coalesce(d.data_source_info,'')::text AS source;

-- name: RenameDocumentFile :exec
UPDATE upload_files SET name=sqlc.arg(name) WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(file_id)::text::uuid AND created_by_role='account';
