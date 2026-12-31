-- name: LegacyMetadataDatasets :many
SELECT s.id::text AS dataset,s.tenant_id::text AS tenant
FROM datasets s
WHERE (sqlc.arg(after_id)::text='' OR s.id>nullif(sqlc.arg(after_id)::text,'')::uuid)
 AND EXISTS(SELECT 1 FROM documents d WHERE d.dataset_id=s.id AND d.tenant_id=s.tenant_id
            AND d.doc_metadata IS NOT NULL AND d.doc_metadata NOT IN ('null'::jsonb,'{}'::jsonb))
ORDER BY s.id LIMIT 50;

-- name: AddLegacyMetadataFields :execrows
-- Match the old newest-document-first scan for the field creator.
WITH candidates AS (
 SELECT DISTINCT ON (k.name) d.tenant_id,d.dataset_id,d.created_by,k.name
 FROM documents d
 CROSS JOIN LATERAL jsonb_object_keys(nullif(d.doc_metadata,'null'::jsonb)) AS k(name)
 WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
   AND k.name<>ALL(sqlc.arg(builtins)::text[])
 ORDER BY k.name,d.created_at DESC,d.id DESC
)
INSERT INTO dataset_metadatas(id,tenant_id,dataset_id,type,name,created_by)
SELECT gen_random_uuid(),c.tenant_id,c.dataset_id,'string',c.name,c.created_by
FROM candidates c
WHERE NOT EXISTS(SELECT 1 FROM dataset_metadatas m
 WHERE m.tenant_id=c.tenant_id AND m.dataset_id=c.dataset_id AND m.name=c.name);

-- name: AddLegacyMetadataBindings :execrows
WITH fields AS (
 SELECT DISTINCT ON (m.name) m.name,m.id,m.tenant_id,m.dataset_id FROM dataset_metadatas m
 WHERE m.tenant_id=sqlc.arg(tenant)::text::uuid AND m.dataset_id=sqlc.arg(dataset)::text::uuid
   AND m.name<>ALL(sqlc.arg(builtins)::text[])
 ORDER BY m.name,m.created_at,m.id
)
INSERT INTO dataset_metadata_bindings(id,tenant_id,dataset_id,metadata_id,document_id,created_by)
SELECT gen_random_uuid(),d.tenant_id,d.dataset_id,f.id,d.id,d.created_by
FROM documents d
 CROSS JOIN LATERAL jsonb_object_keys(nullif(d.doc_metadata,'null'::jsonb)) AS k(name)
 JOIN fields f ON f.tenant_id=d.tenant_id AND f.dataset_id=d.dataset_id AND f.name=k.name
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.dataset_id=sqlc.arg(dataset)::text::uuid
 AND NOT EXISTS(SELECT 1 FROM dataset_metadata_bindings b
    WHERE b.dataset_id=d.dataset_id AND b.tenant_id=d.tenant_id AND b.document_id=d.id AND b.metadata_id=f.id);
