-- name: LegacyProviderPage :many
-- Filtering the literal discriminator selects one table per keyset scan.
-- The candidate page never reads embedding blobs or provider credentials.
WITH legacy AS (
 SELECT 'providers'::text AS source,id,provider_name AS original,''::text AS rerank
 FROM providers
 UNION ALL
 SELECT 'provider_models'::text AS source,id,provider_name AS original,''::text AS rerank
 FROM provider_models
 UNION ALL
 SELECT 'provider_orders'::text AS source,id,provider_name AS original,''::text AS rerank
 FROM provider_orders
 UNION ALL
 SELECT 'tenant_default_models'::text AS source,id,provider_name AS original,''::text AS rerank
 FROM tenant_default_models
 UNION ALL
 SELECT 'tenant_preferred_model_providers'::text AS source,id,provider_name AS original,''::text AS rerank
 FROM tenant_preferred_model_providers
 UNION ALL
 SELECT 'provider_model_settings'::text AS source,id,provider_name AS original,''::text AS rerank
 FROM provider_model_settings
 UNION ALL
 SELECT 'datasets'::text AS source,id,embedding_model_provider AS original,CASE WHEN jsonb_typeof(retrieval_model#>'{reranking_model,reranking_provider_name}')='string'
 THEN retrieval_model#>>'{reranking_model,reranking_provider_name}' ELSE '' END::text AS rerank
 FROM datasets WHERE coalesce(runtime_mode,'general')='general'
 UNION ALL
 SELECT 'embeddings'::text AS source,id,provider_name AS original,''::text AS rerank
 FROM embeddings
 UNION ALL
 SELECT 'dataset_collection_bindings'::text AS source,id,provider_name AS original,''::text AS rerank
 FROM dataset_collection_bindings
 UNION ALL
 SELECT 'tool_builtin_providers'::text AS source,id,provider AS original,''::text AS rerank
 FROM tool_builtin_providers
)
SELECT id::text AS id,original::text AS original,rerank FROM legacy
WHERE source=sqlc.arg(source)::text AND id>sqlc.arg(after_id)::text::uuid
 AND original<>'' AND position('/' IN original)=0
ORDER BY id LIMIT sqlc.arg(batch)::integer;

-- name: MigrateProvidersIDs :execrows
UPDATE providers AS r SET provider_name=p.canonical
FROM jsonb_to_recordset(sqlc.arg(changes)::jsonb) AS p(id uuid,original text,canonical text)
WHERE r.id=p.id AND r.provider_name=p.original;

-- name: MigrateProviderModelsIDs :execrows
UPDATE provider_models AS r SET provider_name=p.canonical
FROM jsonb_to_recordset(sqlc.arg(changes)::jsonb) AS p(id uuid,original text,canonical text)
WHERE r.id=p.id AND r.provider_name=p.original;

-- name: MigrateProviderOrdersIDs :execrows
UPDATE provider_orders AS r SET provider_name=p.canonical
FROM jsonb_to_recordset(sqlc.arg(changes)::jsonb) AS p(id uuid,original text,canonical text)
WHERE r.id=p.id AND r.provider_name=p.original;

-- name: MigrateTenantDefaultModelsIDs :execrows
UPDATE tenant_default_models AS r SET provider_name=p.canonical
FROM jsonb_to_recordset(sqlc.arg(changes)::jsonb) AS p(id uuid,original text,canonical text)
WHERE r.id=p.id AND r.provider_name=p.original;

-- name: MigrateTenantPreferredModelProvidersIDs :execrows
UPDATE tenant_preferred_model_providers AS r SET provider_name=p.canonical
FROM jsonb_to_recordset(sqlc.arg(changes)::jsonb) AS p(id uuid,original text,canonical text)
WHERE r.id=p.id AND r.provider_name=p.original;

-- name: MigrateProviderModelSettingsIDs :execrows
UPDATE provider_model_settings AS r SET provider_name=p.canonical
FROM jsonb_to_recordset(sqlc.arg(changes)::jsonb) AS p(id uuid,original text,canonical text)
WHERE r.id=p.id AND r.provider_name=p.original;

-- name: MigrateDatasetsIDs :execrows
UPDATE datasets AS r SET embedding_model_provider=p.canonical,
 retrieval_model=CASE WHEN p.rerank<>'' THEN
 jsonb_set(r.retrieval_model,'{reranking_model,reranking_provider_name}',to_jsonb(p.rerank),false)
 ELSE r.retrieval_model END
FROM jsonb_to_recordset(sqlc.arg(changes)::jsonb) AS p(id uuid,original text,canonical text,rerank text)
WHERE r.id=p.id AND r.embedding_model_provider=p.original;

-- name: MigrateEmbeddingsIDs :execrows
UPDATE embeddings AS r SET provider_name=p.canonical
FROM jsonb_to_recordset(sqlc.arg(changes)::jsonb) AS p(id uuid,original text,canonical text)
WHERE r.id=p.id AND r.provider_name=p.original;

-- name: MigrateDatasetCollectionBindingsIDs :execrows
UPDATE dataset_collection_bindings AS r SET provider_name=p.canonical
FROM jsonb_to_recordset(sqlc.arg(changes)::jsonb) AS p(id uuid,original text,canonical text)
WHERE r.id=p.id AND r.provider_name=p.original;

-- name: MigrateToolBuiltinProvidersIDs :execrows
UPDATE tool_builtin_providers AS r SET provider=p.canonical
FROM jsonb_to_recordset(sqlc.arg(changes)::jsonb) AS p(id uuid,original text,canonical text)
WHERE r.id=p.id AND r.provider=p.original;
