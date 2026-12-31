-- Keep one reservation for a scheduled workspace/category until the original
-- three-hour deadline. available_at is NULL after completion. During execution
-- it is the lease expiry, allowing a replacement worker to reclaim lost jobs.
CREATE TABLE IF NOT EXISTS public.go_plugin_upgrades (
    tenant_id uuid NOT NULL REFERENCES public.tenants(id) ON DELETE CASCADE,
    category varchar(32) NOT NULL,
    logical_day date NOT NULL,
    settings jsonb NOT NULL,
    deadline timestamptz NOT NULL,
    available_at timestamptz,
    lease uuid,
    PRIMARY KEY (tenant_id, category, logical_day)
);
CREATE INDEX IF NOT EXISTS go_plugin_upgrades_due ON public.go_plugin_upgrades(available_at,tenant_id,category)
    WHERE available_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS go_plugin_upgrades_active ON public.go_plugin_upgrades(available_at)
    WHERE lease IS NOT NULL;
CREATE INDEX IF NOT EXISTS go_plugin_upgrades_expiry ON public.go_plugin_upgrades(deadline);
