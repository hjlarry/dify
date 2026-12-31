-- Cloud billing refresh is separate from index and file cleanup. Pending
-- refreshes for a workspace can share a single lookup until a worker starts it.
ALTER TABLE public.go_knowledge_jobs DROP CONSTRAINT IF EXISTS go_knowledge_jobs_kind_check;
ALTER TABLE public.go_knowledge_jobs ADD CONSTRAINT go_knowledge_jobs_kind_check
    CHECK (kind IN ('ingest','refresh','purge','files','summary','csv','vector_usage'));
CREATE UNIQUE INDEX IF NOT EXISTS go_knowledge_jobs_pending_vector_usage ON public.go_knowledge_jobs(tenant_id)
    WHERE kind='vector_usage' AND attempt=0 AND completed_at IS NULL;
