-- name: ExternalTemplates :many
SELECT e.id::text AS id,e.name,e.description,e.created_by::text AS created_by,e.created_at,
    coalesce(e.settings::jsonb->>'endpoint','')::text AS endpoint,
    (coalesce(e.settings::jsonb->>'api_key','')<>'')::boolean AS authenticated,
    coalesce((SELECT jsonb_agg(jsonb_build_object('id',d.id,'name',d.name) ORDER BY b.created_at,b.id)
        FROM external_knowledge_bindings b JOIN datasets d ON d.tenant_id=b.tenant_id AND d.id=b.dataset_id
        WHERE b.external_knowledge_api_id=e.id AND b.tenant_id=e.tenant_id),'[]'::jsonb)::jsonb AS bindings
FROM external_knowledge_apis e WHERE e.tenant_id=sqlc.arg(tenant)::text::uuid
AND (sqlc.arg(template)::text='' OR e.id::text=sqlc.arg(template)::text)
AND strpos(lower(e.name),lower(sqlc.arg(keyword)::text))>0
ORDER BY e.created_at DESC,e.id DESC LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::bigint;

-- name: CountExternalTemplates :one
SELECT count(*) FROM external_knowledge_apis e WHERE e.tenant_id=sqlc.arg(tenant)::text::uuid
AND strpos(lower(e.name),lower(sqlc.arg(keyword)::text))>0;

-- name: ExternalSettings :one
SELECT coalesce(e.settings,'')::text AS settings FROM external_knowledge_apis e
WHERE e.tenant_id=sqlc.arg(tenant)::text::uuid AND e.id=sqlc.arg(template)::text::uuid;

-- name: CreateExternalTemplate :exec
INSERT INTO external_knowledge_apis(id,tenant_id,name,description,settings,created_by,updated_by)
VALUES(sqlc.arg(template)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(name),'',sqlc.arg(settings)::text,
       sqlc.arg(account)::text::uuid,sqlc.arg(account)::text::uuid);

-- name: UpdateExternalTemplate :execrows
UPDATE external_knowledge_apis SET name=sqlc.arg(name),settings=sqlc.arg(settings)::text,
    updated_by=sqlc.arg(account)::text::uuid,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(template)::text::uuid
AND (sqlc.arg(expected)::text='' OR settings::jsonb->>'api_key'=sqlc.arg(expected)::text);

-- name: DeleteExternalTemplate :execrows
DELETE FROM external_knowledge_apis WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(template)::text::uuid;

-- name: ExternalTarget :one
SELECT b.external_knowledge_id,coalesce(e.settings,'')::text AS settings,d.retrieval_model
FROM datasets d JOIN external_knowledge_bindings b ON b.dataset_id=d.id AND b.tenant_id=d.tenant_id
JOIN external_knowledge_apis e ON e.id=b.external_knowledge_api_id AND e.tenant_id=d.tenant_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id=sqlc.arg(dataset)::text::uuid AND d.provider='external'
ORDER BY b.created_at,b.id LIMIT 1;

-- name: AddDatasetQuery :execrows
INSERT INTO dataset_queries(dataset_id,content,source,source_app_id,created_by_role,created_by)
SELECT d.id,sqlc.arg(content),sqlc.arg(source),nullif(sqlc.arg(app)::text,'')::uuid,sqlc.arg(role),sqlc.arg(actor)::text::uuid
FROM datasets d WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.id=sqlc.arg(dataset)::text::uuid FOR SHARE;
