-- One onboarding job per workspace. Preserve the selected package versions
-- and the daemon's task across worker restarts. No credentials are stored.
CREATE TABLE IF NOT EXISTS public.go_plugin_defaults (
    tenant_id uuid PRIMARY KEY REFERENCES public.tenants(id) ON DELETE CASCADE,
    plugin_ids text[] NOT NULL,
    identifiers text[] NOT NULL DEFAULT '{}',
    task_id uuid,
    lease uuid,
    available_at timestamptz NOT NULL DEFAULT now(),
    attempt integer NOT NULL DEFAULT 0,
    failed_at timestamptz,
    failure text
);
CREATE INDEX IF NOT EXISTS go_plugin_defaults_due ON public.go_plugin_defaults(available_at,tenant_id)
    WHERE failed_at IS NULL;
