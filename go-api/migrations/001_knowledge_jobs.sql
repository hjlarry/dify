-- Additional durable work for the Go knowledge worker. Apply separately
-- from the legacy 1.21.1 migrations. A delete must survive its parent row.
CREATE TABLE IF NOT EXISTS public.go_knowledge_jobs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id uuid NOT NULL,
    dataset_id uuid NOT NULL,
    document_id uuid,
    kind text NOT NULL CHECK (kind IN ('ingest','refresh','purge','files','summary','csv')),
    details jsonb NOT NULL DEFAULT '{}'::jsonb,
    attempt integer NOT NULL DEFAULT 0,
    available_at timestamptz NOT NULL DEFAULT now(),
    lease uuid,
    last_error text,
    completed_at timestamptz,
    result jsonb,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS go_knowledge_jobs_ready ON public.go_knowledge_jobs (available_at,id) WHERE completed_at IS NULL;
CREATE INDEX IF NOT EXISTS go_knowledge_jobs_owner ON public.go_knowledge_jobs (tenant_id,dataset_id,document_id,id) WHERE completed_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS go_knowledge_jobs_public_id ON public.go_knowledge_jobs (tenant_id,(details->>'job_id')) WHERE details->>'job_id' IS NOT NULL;
