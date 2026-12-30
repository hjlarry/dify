-- Space creation and its optional first import must commit together.
-- Keep only the replay digest and outcome after the import finishes.
CREATE TABLE IF NOT EXISTS public.go_knowledge_fs_initial_sources (
    tenant_id uuid NOT NULL,
    operation_id uuid NOT NULL,
    control_space_id uuid NOT NULL,
    account_id uuid NOT NULL,
    selection_hash text NOT NULL,
    payload jsonb,
    workflow_id text NOT NULL DEFAULT '',
    available_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    lease uuid,
    attempts integer NOT NULL DEFAULT 0,
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','completed','failed')),
    PRIMARY KEY (tenant_id,operation_id),
    UNIQUE (tenant_id,control_space_id),
    CHECK ((state='queued')=(payload IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS go_knowledge_fs_initial_sources_due
    ON public.go_knowledge_fs_initial_sources (available_at,operation_id) WHERE state='queued';
