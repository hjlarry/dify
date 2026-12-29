-- Retired rows remain the source of truth until the Agent backend confirms
-- destruction. One lease covers the workspace and all of its bindings.
CREATE TABLE IF NOT EXISTS public.go_agent_collection (
    tenant_id uuid NOT NULL,
    kind text NOT NULL,
    resource_id uuid NOT NULL,
    lease uuid,
    available_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id,kind,resource_id)
);
CREATE INDEX IF NOT EXISTS go_agent_collection_due
    ON public.go_agent_collection (available_at,resource_id);
