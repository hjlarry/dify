-- name: CachedEmbeddings :many
SELECT hash,embedding FROM embeddings
 WHERE provider_name = sqlc.arg(provider) AND model_name = sqlc.arg(model)
 AND hash = ANY(sqlc.arg(hashes)::text[]);

-- name: SaveEmbeddings :exec
INSERT INTO embeddings (provider_name,model_name,hash,embedding)
 SELECT sqlc.arg(provider)::text, sqlc.arg(model)::text, unnest(sqlc.arg(hashes)::text[]), unnest(sqlc.arg(vectors)::bytea[])
 ON CONFLICT (model_name,hash,provider_name) DO UPDATE SET embedding=excluded.embedding;
