-- name: PurgePluginUpgrades :exec
DELETE FROM go_plugin_upgrades
WHERE deadline<=now() AND (lease IS NULL OR available_at<=now());

-- name: HasPluginUpgrades :one
SELECT EXISTS (
 SELECT 1 FROM tenant_plugin_auto_upgrade_strategies s JOIN tenants t ON t.id=s.tenant_id
 WHERE t.status='normal' AND s.strategy_setting IN ('latest','fix_only')
 AND s.upgrade_time_of_day>=sqlc.arg(window_start)::int AND s.upgrade_time_of_day<sqlc.arg(window_start)::int+900
 AND s.upgrade_time_of_day BETWEEN 0 AND 86399
);

-- name: SchedulePluginUpgrades :execrows
WITH due AS (
 SELECT s.tenant_id,s.category,
        jsonb_build_object('strategy_setting',s.strategy_setting,'upgrade_mode',s.upgrade_mode,
                           'upgrade_time_of_day',s.upgrade_time_of_day,'include_plugins',s.include_plugins,
                           'exclude_plugins',s.exclude_plugins) AS settings,
        (row_number() OVER (ORDER BY s.tenant_id,s.category)-1)/20 AS batch_number,
        (count(*) OVER ()+19)/20 AS batches
 FROM tenant_plugin_auto_upgrade_strategies s JOIN tenants t ON t.id=s.tenant_id
 WHERE t.status='normal' AND s.strategy_setting IN ('latest','fix_only')
 AND s.upgrade_time_of_day>=sqlc.arg(window_start)::int AND s.upgrade_time_of_day<sqlc.arg(window_start)::int+900
 AND s.upgrade_time_of_day BETWEEN 0 AND 86399
)
INSERT INTO go_plugin_upgrades(tenant_id,category,logical_day,settings,deadline,available_at)
SELECT tenant_id,category,(sqlc.arg(anchor)::timestamptz AT TIME ZONE 'UTC')::date,settings,
       sqlc.arg(anchor)::timestamptz+interval '3 hours',
       sqlc.arg(anchor)::timestamptz+interval '15 minutes'*batch_number/batches
FROM due WHERE sqlc.arg(anchor)::timestamptz+interval '3 hours'>now()
ON CONFLICT (tenant_id,category,logical_day) DO NOTHING;

-- name: LockPluginUpgradeAdmission :exec
SELECT pg_advisory_xact_lock(hashtextextended('plugin-upgrade-admission',0));

-- name: ClaimPluginUpgrade :one
WITH candidate AS (
 SELECT j.tenant_id,j.category,j.logical_day
 FROM go_plugin_upgrades j JOIN tenants t ON t.id=j.tenant_id
 WHERE j.available_at<=now() AND j.deadline>now() AND t.status='normal'
 AND (SELECT count(*) FROM go_plugin_upgrades active WHERE active.lease IS NOT NULL AND active.available_at>now())<20
 AND NOT EXISTS (SELECT 1 FROM go_plugin_upgrades other
                 WHERE other.tenant_id=j.tenant_id AND other.category=j.category AND other.lease IS NOT NULL AND other.available_at>now())
 ORDER BY j.available_at,j.tenant_id,j.category
 LIMIT 1 FOR UPDATE OF j SKIP LOCKED
)
UPDATE go_plugin_upgrades j SET lease=sqlc.arg(lease)::text::uuid,available_at=now()+interval '31 minutes'
FROM candidate c WHERE j.tenant_id=c.tenant_id AND j.category=c.category AND j.logical_day=c.logical_day
RETURNING j.tenant_id::text AS tenant,j.category,j.settings;

-- name: FinishPluginUpgrade :execrows
UPDATE go_plugin_upgrades SET available_at=NULL, lease=NULL
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND category=sqlc.arg(category)::text
 AND lease=sqlc.arg(lease)::text::uuid AND available_at>now();
