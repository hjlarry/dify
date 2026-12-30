-- name: RegisterMCPClient :exec
INSERT INTO oauth_clients (id,client_id,client_id_hash,kind,name,redirect_uris,created_at)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(client_id),sqlc.arg(digest),'dcr',sqlc.arg(name),sqlc.arg(uris)::jsonb,sqlc.arg(created_at));

-- name: PurgeIdleMCPClients :exec
DELETE FROM oauth_clients c
WHERE c.kind='dcr' AND coalesce(c.last_used_at,c.created_at)<now()-interval '30 days'
AND NOT EXISTS(SELECT 1 FROM oauth_grants g WHERE g.client_ref=c.id AND g.revoked_at IS NULL
 AND (g.expires_at IS NULL OR g.expires_at>now()));

-- name: FindMCPClient :one
SELECT id::text AS id,client_id,kind,name,redirect_uris,metadata_fetched_at,created_at
FROM oauth_clients WHERE client_id_hash=sqlc.arg(digest) AND client_id=sqlc.arg(client_id);

-- name: SaveMCPMetadata :one
INSERT INTO oauth_clients(id,client_id,client_id_hash,kind,name,redirect_uris,metadata_fetched_at)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(client_id),sqlc.arg(digest),'cimd',sqlc.arg(name),sqlc.arg(uris)::jsonb,now())
ON CONFLICT (client_id_hash) DO UPDATE SET name=excluded.name,redirect_uris=excluded.redirect_uris,
 metadata_fetched_at=excluded.metadata_fetched_at
WHERE oauth_clients.client_id=excluded.client_id AND oauth_clients.kind='cimd'
RETURNING id::text AS id,metadata_fetched_at,created_at;
