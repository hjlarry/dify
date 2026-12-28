-- name: DatasetMetadataFields :many
SELECT m.id::text AS id,m.name,m.type, (SELECT count(*) FROM dataset_metadata_bindings b
   WHERE b.tenant_id=m.tenant_id AND b.dataset_id=m.dataset_id AND b.metadata_id=m.id)::bigint AS bindings
FROM dataset_metadatas m WHERE m.tenant_id=sqlc.arg(tenant)::text::uuid AND m.dataset_id=sqlc.arg(dataset)::text::uuid
ORDER BY m.created_at,m.id;

-- name: MetadataEnabled :one
SELECT built_in_field_enabled FROM datasets
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(dataset)::text::uuid;

-- name: AddMetadataField :exec
INSERT INTO dataset_metadatas(id,tenant_id,dataset_id,type,name,created_by)
VALUES(sqlc.arg(field)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(dataset)::text::uuid,
       sqlc.arg(kind),sqlc.arg(name),sqlc.arg(account)::text::uuid);

-- name: RenameMetadataField :exec
UPDATE dataset_metadatas SET name=sqlc.arg(name),updated_by=sqlc.arg(account)::text::uuid,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(field)::text::uuid;

-- name: MoveMetadataValues :exec
UPDATE documents d SET doc_metadata=(d.doc_metadata-sqlc.arg(old_name)::text) ||
    CASE WHEN sqlc.arg(removing)::boolean THEN '{}'::jsonb
         ELSE jsonb_build_object(sqlc.arg(new_name)::text,d.doc_metadata->sqlc.arg(old_name)::text) END
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
AND jsonb_exists(d.doc_metadata,sqlc.arg(old_name)::text) AND EXISTS(
    SELECT 1 FROM dataset_metadata_bindings b WHERE b.document_id=d.id AND b.tenant_id=d.tenant_id
    AND b.dataset_id=d.dataset_id AND b.metadata_id=sqlc.arg(field)::text::uuid);

-- name: DropMetadataField :exec
WITH bindings AS (
    DELETE FROM dataset_metadata_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid
    AND dataset_id=sqlc.arg(dataset)::text::uuid AND metadata_id=sqlc.arg(field)::text::uuid
)
DELETE FROM dataset_metadatas WHERE tenant_id=sqlc.arg(tenant)::text::uuid
AND dataset_id=sqlc.arg(dataset)::text::uuid AND id=sqlc.arg(field)::text::uuid;

-- name: ToggleBuiltinMetadata :exec
UPDATE datasets SET built_in_field_enabled=sqlc.arg(enabled),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(dataset)::text::uuid;

-- name: RefreshBuiltinMetadata :exec
UPDATE documents d SET doc_metadata=CASE WHEN sqlc.arg(enabled)::boolean THEN
    coalesce(d.doc_metadata,'{}'::jsonb) || jsonb_build_object(
        'document_name',d.name,'uploader',(SELECT a.name FROM accounts a WHERE a.id=d.created_by),
        'upload_date',extract(epoch FROM d.created_at),'last_update_date',extract(epoch FROM d.updated_at),
        'source',CASE d.data_source_type WHEN 'upload_file' THEN 'file_upload' WHEN 'local_file' THEN 'file_upload'
             WHEN 'website_crawl' THEN 'website' WHEN 'notion_import' THEN 'notion' ELSE d.data_source_type END)
    ELSE d.doc_metadata - ARRAY['document_name','uploader','upload_date','last_update_date','source']::text[] END
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
AND (cardinality(sqlc.arg(documents)::text[])=0 OR d.id::text=ANY(sqlc.arg(documents)::text[]));

-- name: WriteDocumentMetadata :execrows
UPDATE documents d SET doc_metadata=CASE WHEN sqlc.arg(merge_fields)::boolean
    THEN coalesce(d.doc_metadata,'{}'::jsonb)||sqlc.arg(fields)::jsonb ELSE sqlc.arg(fields)::jsonb END
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
AND d.id=sqlc.arg(document)::text::uuid;

-- name: ClearMetadataBindings :exec
DELETE FROM dataset_metadata_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid
AND dataset_id=sqlc.arg(dataset)::text::uuid AND document_id=sqlc.arg(document)::text::uuid;

-- name: AddMetadataBindings :exec
INSERT INTO dataset_metadata_bindings(tenant_id,dataset_id,metadata_id,document_id,created_by)
SELECT m.tenant_id,m.dataset_id,m.id,sqlc.arg(document)::text::uuid,sqlc.arg(account)::text::uuid FROM dataset_metadatas m
WHERE m.tenant_id=sqlc.arg(tenant)::text::uuid AND m.dataset_id=sqlc.arg(dataset)::text::uuid AND m.id::text=ANY(sqlc.arg(fields)::text[])
AND NOT EXISTS(SELECT 1 FROM dataset_metadata_bindings b WHERE b.tenant_id=m.tenant_id AND b.dataset_id=m.dataset_id
    AND b.document_id=sqlc.arg(document)::text::uuid AND b.metadata_id=m.id);
