-- Additive: the 1.21.1 application and its workers do not need this table.
CREATE TABLE public.go_tenant_engine_preferences (
    tenant_id uuid PRIMARY KEY REFERENCES public.tenants(id) ON DELETE CASCADE,
    engine text NOT NULL CHECK (engine IN ('python', 'go')),
    updated_by uuid NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
