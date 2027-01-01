-- sqlc only. Migration 024 supplies these tables inside a guarded DO block,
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

-- Columns used by the workflow pause host. The application owns payloads.
CREATE TABLE public.external_agent_invocations (
    id uuid NOT NULL PRIMARY KEY,
    tenant_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    app_id uuid,
    origin character varying(32) NOT NULL,
    initiator_id uuid,
    binding_epoch character varying(255),
    connection_revision_id uuid,
    submission_state character varying(32) NOT NULL,
    remote_task_id character varying(512),
    remote_context_id character varying(512),
    remote_state character varying(32),
    runtime_snapshot jsonb NOT NULL,
    response_payload jsonb,
    workflow_run_id uuid,
    node_execution_id uuid,
    node_id character varying(255),
    frame_id character varying(255) NOT NULL,
    execution_key character varying(64) NOT NULL,
    sequence integer NOT NULL,
    local_state character varying(32) NOT NULL,
    deleted_at timestamp without time zone
);

CREATE TABLE public.external_agent_connection_revisions (
    id uuid NOT NULL PRIMARY KEY,
    tenant_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    auth_type character varying(16) NOT NULL,
    credential_ciphertext text,
    agent_card jsonb NOT NULL,
    secret_cleared_at timestamp without time zone
);
