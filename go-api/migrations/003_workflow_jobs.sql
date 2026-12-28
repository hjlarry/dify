-- Additive host state. Keep 1.21.1 workflow tables readable without the
-- worker, including after publication, a worker exit, or a later rollback.
CREATE TABLE IF NOT EXISTS public.go_workflow_jobs (
    run_id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    task_id uuid NOT NULL UNIQUE,
    payload bytea NOT NULL,
    state text NOT NULL CHECK (state IN ('ready','running','paused','finished')),
    available_at timestamptz NOT NULL DEFAULT now(),
    lease uuid,
    attempt integer NOT NULL DEFAULT 0,
    event_seq bigint NOT NULL DEFAULT 0,
    pause_id uuid,
    checkpoint bytea,
    effect_pending boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS go_workflow_ready ON public.go_workflow_jobs(available_at,run_id)
    WHERE state IN ('ready','running');
CREATE INDEX IF NOT EXISTS go_workflow_active ON public.go_workflow_jobs(tenant_id,app_id)
    WHERE state IN ('ready','running');

-- A durable stream decouples the worker from HTTP readers. The sequence is
-- issued by the run's writer under the lease lock, also on resume.
CREATE TABLE IF NOT EXISTS public.go_workflow_events (
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    run_id uuid NOT NULL REFERENCES public.go_workflow_jobs(run_id) ON DELETE CASCADE,
    seq bigint NOT NULL,
    kind text NOT NULL,
    body bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(run_id,seq)
);
CREATE INDEX IF NOT EXISTS go_workflow_events_age ON public.go_workflow_events(created_at);
