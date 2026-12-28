-- Additional durable work for the Go knowledge worker. Apply separately
-- from the legacy 1.21.1 migrations. A delete must survive its parent row.
CREATE TABLE IF NOT EXISTS public.go_knowledge_jobs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id uuid NOT NULL,
    dataset_id uuid NOT NULL,
    document_id uuid,
    kind text NOT NULL CHECK (kind IN ('ingest','refresh','purge','files','summary')),
    details jsonb NOT NULL DEFAULT '{}'::jsonb,
    attempt integer NOT NULL DEFAULT 0,
    available_at timestamptz NOT NULL DEFAULT now(),
    lease uuid,
    last_error text,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS go_knowledge_jobs_ready ON public.go_knowledge_jobs (available_at,id);
CREATE INDEX IF NOT EXISTS go_knowledge_jobs_owner ON public.go_knowledge_jobs (tenant_id,dataset_id,document_id,id);
