-- Live direct generations only. Workflow-backed conversations use the
-- workflow job lease. No prompt, credential or provider payload is kept here.
CREATE TABLE IF NOT EXISTS public.go_message_tasks (
    task_id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    message_id uuid NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    stopping boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS go_message_tasks_active ON public.go_message_tasks(tenant_id, app_id, expires_at);
