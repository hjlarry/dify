-- name: StartToolModel :one
INSERT INTO tool_model_invokes (
    tenant_id, user_id, provider, tool_type, tool_name, model_parameters, prompt_messages,
    model_response, prompt_tokens, answer_tokens, answer_unit_price, answer_price_unit,
    provider_response_latency, total_price, currency
) VALUES (
    sqlc.arg(tenant)::text::uuid, sqlc.arg(actor)::text::uuid, sqlc.arg(provider),
    sqlc.arg(tool_type), sqlc.arg(tool_name), sqlc.arg(model_parameters), sqlc.arg(prompt_messages),
    '', sqlc.arg(prompt_tokens), 0, 0, 0, 0, 0, 'USD'
) RETURNING id::text AS id;

-- name: FinishToolModel :execrows
UPDATE tool_model_invokes SET
    model_response = sqlc.arg(response),
    answer_tokens = coalesce((sqlc.arg(usage)::text::jsonb->>'completion_tokens')::integer, 0),
    answer_unit_price = coalesce((sqlc.arg(usage)::text::jsonb->>'completion_unit_price')::numeric, 0),
    answer_price_unit = coalesce((sqlc.arg(usage)::text::jsonb->>'completion_price_unit')::numeric, 0),
    provider_response_latency = coalesce((sqlc.arg(usage)::text::jsonb->>'latency')::double precision, 0),
    total_price = coalesce((sqlc.arg(usage)::text::jsonb->>'total_price')::numeric, 0),
    currency = coalesce(sqlc.arg(usage)::text::jsonb->>'currency', 'USD'),
    updated_at = CURRENT_TIMESTAMP(0)
WHERE tenant_id = sqlc.arg(tenant)::text::uuid AND id = sqlc.arg(id)::text::uuid;
