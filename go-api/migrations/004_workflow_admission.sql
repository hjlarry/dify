-- The worker must never enter the graph while a Cloud debit is unconfirmed.
ALTER TABLE public.go_workflow_jobs ADD COLUMN IF NOT EXISTS admitted_at timestamptz;
