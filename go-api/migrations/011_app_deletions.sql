-- The application and its access paths disappear atomically. Destructive
-- storage work is retryable and must outlive either process.
CREATE TABLE IF NOT EXISTS public.go_app_deletions (
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    available_at timestamptz NOT NULL DEFAULT now(),
    lease uuid,
    attempt integer NOT NULL DEFAULT 0,
    uploads_after uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(tenant_id,app_id)
);
CREATE INDEX IF NOT EXISTS go_app_deletions_due ON public.go_app_deletions(available_at,app_id);
