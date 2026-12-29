-- Idempotent per-space delivery. Retain a digest for duplicate acknowledgments,
-- but clear the question, answer and evidence as soon as delivery ends.
CREATE TABLE IF NOT EXISTS public.go_agent_investigations (
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    report_id uuid NOT NULL,
    digest bytea NOT NULL,
    payload bytea,
    state text NOT NULL DEFAULT 'ready' CHECK (state IN ('ready','running','sent','rejected','failed')),
    available_at timestamptz NOT NULL DEFAULT now(),
    attempt integer NOT NULL DEFAULT 0,
    lease uuid,
    PRIMARY KEY (tenant_id,app_id,report_id),
    CHECK ((state IN ('ready','running')) = (payload IS NOT NULL)),
    CHECK ((state='running') = (lease IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS go_agent_investigations_ready ON public.go_agent_investigations(available_at,report_id)
    WHERE state IN ('ready','running');
