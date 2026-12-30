-- Cloud application deletion commits the control-plane cleanup independently
-- of local storage reclamation and its potentially long-running batches.
CREATE TABLE IF NOT EXISTS public.go_network_binding_cleanups (
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    available_at timestamptz NOT NULL DEFAULT clock_timestamp() + interval '10 seconds',
    lease uuid,
    attempt integer NOT NULL DEFAULT 0,
    PRIMARY KEY(tenant_id,app_id)
);
CREATE INDEX IF NOT EXISTS go_network_binding_cleanups_due
    ON public.go_network_binding_cleanups(available_at,app_id) WHERE attempt < 25;
