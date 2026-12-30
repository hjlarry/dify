-- Deletion markers double as durable work after process restarts.
CREATE INDEX IF NOT EXISTS go_workflow_archive_deletions
    ON public.workflow_run_archive_bundles (tenant_id,year,month,updated_at)
    WHERE deletion_status IN ('pending','processing');
