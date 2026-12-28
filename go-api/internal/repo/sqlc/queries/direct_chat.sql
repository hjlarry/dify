-- name: DirectModelConfig :one
SELECT m.id::text AS id,to_jsonb(m)::jsonb AS config
FROM apps a JOIN app_model_configs m ON m.app_id=a.id
 AND m.id=coalesce(nullif(sqlc.arg(pinned)::text,'')::uuid,a.app_model_config_id)
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.mode=sqlc.arg(mode_)::text AND a.status='normal';
