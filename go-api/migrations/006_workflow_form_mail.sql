-- Insert the delivery intent with the paused run. The worker fetches the
-- recipient token from the existing v1 tables only for an active form.
CREATE TABLE IF NOT EXISTS public.go_workflow_form_mail (
    recipient_id uuid PRIMARY KEY,
    run_id uuid NOT NULL REFERENCES public.go_workflow_jobs(run_id) ON DELETE CASCADE,
    available_at timestamptz NOT NULL DEFAULT now(),
    attempt integer NOT NULL DEFAULT 0,
    lease uuid,
    failed_at timestamptz
);
CREATE INDEX IF NOT EXISTS go_form_mail_due ON public.go_workflow_form_mail(available_at,recipient_id) WHERE failed_at IS NULL;
