-- sqlc only. Migration 024 supplies this table inside a guarded DO block,
-- whose contents are opaque to the SQL parser.
CREATE TABLE public.external_agent_heads (
    agent_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    active_connection_revision_id uuid,
    enabled boolean NOT NULL,
    tracing_enabled boolean NOT NULL,
    metadata_revision integer NOT NULL,
    row_version integer NOT NULL,
    test_display_generation integer NOT NULL,
    overrides jsonb NOT NULL,
    deleted_at timestamp without time zone,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL
);
