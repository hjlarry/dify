-- name: InitializeAccountTour :exec
INSERT INTO account_step_by_step_tour_states AS t
  (id,account_id,first_workspace_id,completed_task_ids,manually_enabled_workspace_ids,manually_disabled_workspace_ids)
SELECT gen_random_uuid(), a.id, sqlc.arg(workspace_id)::text::uuid, '[]', '[]', '[]'
FROM accounts AS a
WHERE a.id=sqlc.arg(account_id)::text::uuid
  AND CASE WHEN sqlc.arg(cloud)::boolean THEN coalesce(a.first_workspace_created_at,a.initialized_at)
           ELSE coalesce(a.initialized_at,a.created_at) END >= sqlc.arg(started_at)::timestamp
ON CONFLICT (account_id) DO UPDATE SET first_workspace_id=EXCLUDED.first_workspace_id, updated_at=CURRENT_TIMESTAMP
WHERE t.first_workspace_id IS NULL;

-- name: AccountTour :one
SELECT * FROM account_step_by_step_tour_states WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: EnsureManualTour :exec
INSERT INTO account_step_by_step_tour_states
  (id,account_id,completed_task_ids,manually_enabled_workspace_ids,manually_disabled_workspace_ids)
VALUES (gen_random_uuid(),sqlc.arg(account_id)::text::uuid,'[]','[]','[]')
ON CONFLICT (account_id) DO NOTHING;

-- name: LockAccountTour :one
SELECT * FROM account_step_by_step_tour_states WHERE account_id=sqlc.arg(account_id)::text::uuid FOR UPDATE;

-- name: UpdateAccountTour :one
UPDATE account_step_by_step_tour_states SET skipped=sqlc.arg(skipped)::boolean,
 completed_task_ids=sqlc.arg(completed)::jsonb, manually_enabled_workspace_ids=sqlc.arg(enabled)::jsonb,
 manually_disabled_workspace_ids=sqlc.arg(disabled)::jsonb, updated_at=CURRENT_TIMESTAMP
WHERE account_id=sqlc.arg(account_id)::text::uuid RETURNING updated_at;
