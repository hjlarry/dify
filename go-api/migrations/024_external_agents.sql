-- These are the original 1.21.1 tables (Alembic 2c85aed4013a). Python
-- installations already have them. Only the initial Go baseline omitted them.
DO $external$
DECLARE
    required_tables constant text[] := ARRAY[
        'external_agent_commands',
        'external_agent_connection_revisions',
        'external_agent_context_slots',
        'external_agent_data_tombstones',
        'external_agent_file_leases',
        'external_agent_heads',
        'external_agent_invocations',
        'external_agent_operations',
        'external_agent_trace_deliveries',
        'external_agent_trace_receipts',
        'external_agent_trace_records',
        'external_agent_trace_steps',
        'external_agent_trace_targets',
        'external_agent_trace_usage_summaries',
        'external_agent_tracing_configs',
        'external_agent_verifications',
        'external_workflow_budgets'
    ];
    present integer;
BEGIN
    SELECT count(*) INTO present FROM pg_catalog.pg_tables
    WHERE schemaname = 'public' AND tablename = ANY(required_tables);
    IF present = cardinality(required_tables) THEN
        RETURN;
    ELSIF present <> 0 THEN
        RAISE EXCEPTION 'incomplete External Agents schema, expected all or none of the 1.21.1 tables';
    END IF;

CREATE TABLE public.external_agent_commands (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    invocation_id uuid NOT NULL,
    command_key character varying(255) NOT NULL,
    kind character varying(32) NOT NULL,
    next_run_at timestamp without time zone NOT NULL,
    state character varying(24) NOT NULL,
    lease_token uuid,
    lease_until timestamp without time zone,
    fence integer NOT NULL,
    attempts integer NOT NULL,
    background boolean NOT NULL,
    publish_after timestamp without time zone,
    endpoint_key character varying(64),
    payload jsonb NOT NULL,
    created_at timestamp without time zone NOT NULL
);

CREATE TABLE public.external_agent_connection_revisions (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    endpoint text NOT NULL,
    interface_url text NOT NULL,
    auth_type character varying(16) NOT NULL,
    credential_ciphertext text,
    agent_card jsonb NOT NULL,
    capabilities jsonb NOT NULL,
    fingerprint character varying(64) NOT NULL,
    auth_check character varying(32) NOT NULL,
    created_by uuid NOT NULL,
    verified_at timestamp without time zone NOT NULL,
    profile character varying(64) NOT NULL,
    secret_cleared_at timestamp without time zone,
    created_at timestamp without time zone NOT NULL
);

CREATE TABLE public.external_agent_context_slots (
    key character varying(64) NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    conversation_id uuid NOT NULL,
    node_id character varying(255) NOT NULL,
    agent_id uuid NOT NULL,
    connection_revision_id uuid NOT NULL,
    binding_epoch character varying(255) NOT NULL,
    frame_scope character varying(255) NOT NULL,
    server_context_id character varying(512),
    reserved_invocation_id uuid,
    unresolved boolean NOT NULL,
    version integer NOT NULL,
    deleted_at timestamp without time zone,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL
);

CREATE TABLE public.external_agent_data_tombstones (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    owner_kind character varying(32) NOT NULL,
    owner_id character varying(255) NOT NULL,
    deleted_at timestamp without time zone NOT NULL
);

CREATE TABLE public.external_agent_file_leases (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    file_id uuid NOT NULL,
    owner_id uuid NOT NULL,
    purpose character varying(24) NOT NULL,
    expires_at timestamp without time zone NOT NULL,
    invocation_id uuid,
    agent_id uuid,
    page_session_id character varying(255),
    artifact_id character varying(512),
    part_index integer,
    file_value jsonb,
    size bigint,
    media_type character varying(255),
    storage_key text,
    content_hash character varying(64),
    write_state character varying(16) NOT NULL,
    write_lease_until timestamp without time zone,
    cleanup_after timestamp without time zone,
    temporary_copy boolean NOT NULL,
    released_at timestamp without time zone,
    created_at timestamp without time zone NOT NULL
);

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

CREATE TABLE public.external_agent_invocations (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    request_key character varying(255) NOT NULL,
    execution_key character varying(64) NOT NULL,
    origin character varying(32) NOT NULL,
    initiator_id uuid,
    app_id uuid,
    workflow_run_id uuid,
    node_execution_id uuid,
    node_id character varying(255),
    frame_id character varying(255) NOT NULL,
    binding_epoch character varying(255),
    context_slot_key character varying(64),
    connection_revision_id uuid,
    sequence integer NOT NULL,
    retry_of uuid,
    message_id character varying(255),
    remote_task_id character varying(512),
    remote_context_id character varying(512),
    submission_state character varying(32) NOT NULL,
    local_state character varying(32) NOT NULL,
    remote_state character varying(32),
    cancel_state character varying(32) NOT NULL,
    version integer NOT NULL,
    test_generation integer,
    tracing_enabled boolean NOT NULL,
    request_payload jsonb NOT NULL,
    runtime_snapshot jsonb NOT NULL,
    job_config jsonb NOT NULL,
    response_payload jsonb,
    outputs jsonb,
    asset_snapshot jsonb NOT NULL,
    error_code character varying(96),
    error_message text,
    started_at timestamp without time zone,
    dispatched_at timestamp without time zone,
    ended_at timestamp without time zone,
    local_wait_ended_at timestamp without time zone,
    wait_deadline timestamp without time zone,
    logical_deadline timestamp without time zone,
    tracking_deadline timestamp without time zone,
    cancellation_deadline timestamp without time zone,
    retention_expires_at timestamp without time zone,
    test_expires_at timestamp without time zone,
    deleted_at timestamp without time zone,
    background_queries integer NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL
);

CREATE TABLE public.external_agent_operations (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    actor_id uuid NOT NULL,
    kind character varying(32) NOT NULL,
    idempotency_key character varying(255) NOT NULL,
    fingerprint character varying(64) NOT NULL,
    resource_id uuid NOT NULL,
    result jsonb NOT NULL,
    created_at timestamp without time zone NOT NULL
);

CREATE TABLE public.external_agent_trace_deliveries (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    invocation_id uuid NOT NULL,
    delivery_key character varying(64) NOT NULL,
    target_kind character varying(16) NOT NULL,
    target_id uuid NOT NULL,
    provider character varying(32) NOT NULL,
    config_revision character varying(64) NOT NULL,
    payload_revision integer NOT NULL,
    encrypted_config jsonb NOT NULL,
    trace_payload jsonb NOT NULL,
    capture_content boolean NOT NULL,
    state character varying(24) NOT NULL,
    attempts integer NOT NULL,
    lease_token uuid,
    lease_until timestamp without time zone,
    next_attempt_at timestamp without time zone,
    error_code character varying(96),
    trace_url text,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL
);

CREATE TABLE public.external_agent_trace_receipts (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    invocation_id uuid NOT NULL,
    receipt_key character varying(64) NOT NULL,
    payload_hash character varying(64) NOT NULL,
    source_id character varying(512) NOT NULL,
    dialect character varying(32) NOT NULL,
    received_at timestamp without time zone NOT NULL
);

CREATE TABLE public.external_agent_trace_records (
    invocation_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    state character varying(24) NOT NULL,
    revision integer NOT NULL,
    targets_frozen boolean NOT NULL,
    payload_bytes bigint NOT NULL,
    diagnostics jsonb NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL
);

CREATE TABLE public.external_agent_trace_steps (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    invocation_id uuid NOT NULL,
    step_key character varying(64) NOT NULL,
    payload_hash character varying(64) NOT NULL,
    trace_path jsonb NOT NULL,
    remote_trace_id character varying(512) NOT NULL,
    remote_step_id character varying(512) NOT NULL,
    parent_step_id character varying(512),
    resolved_parent_key character varying(64),
    kind character varying(32),
    name character varying(512),
    started_at timestamp without time zone,
    ended_at timestamp without time zone,
    status character varying(64),
    error text,
    total_tokens bigint,
    raw_data jsonb NOT NULL
);

CREATE TABLE public.external_agent_trace_targets (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    invocation_id uuid NOT NULL,
    target_kind character varying(16) NOT NULL,
    target_id uuid NOT NULL,
    provider character varying(32) NOT NULL,
    config_revision character varying(64) NOT NULL,
    encrypted_config jsonb NOT NULL,
    capture_content boolean NOT NULL,
    capture_policy jsonb
);

CREATE TABLE public.external_agent_trace_usage_summaries (
    invocation_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    total_tokens bigint NOT NULL,
    source_path character varying(512) NOT NULL,
    adapter character varying(128) NOT NULL,
    revision integer NOT NULL,
    updated_at timestamp without time zone NOT NULL
);

CREATE TABLE public.external_agent_tracing_configs (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    provider character varying(32) NOT NULL,
    encrypted_config jsonb NOT NULL,
    enabled boolean NOT NULL,
    capture_content boolean NOT NULL,
    revision integer NOT NULL,
    updated_at timestamp without time zone NOT NULL
);

CREATE TABLE public.external_agent_verifications (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    actor_id uuid NOT NULL,
    endpoint text NOT NULL,
    interface_url text NOT NULL,
    auth_type character varying(16) NOT NULL,
    credential_ciphertext text,
    auth_check character varying(32) NOT NULL,
    agent_card jsonb NOT NULL,
    capabilities jsonb NOT NULL,
    fingerprint character varying(64) NOT NULL,
    expires_at timestamp without time zone NOT NULL,
    agent_id uuid,
    expected_connection_revision_id uuid,
    consumed_at timestamp without time zone,
    created_at timestamp without time zone NOT NULL
);

CREATE TABLE public.external_workflow_budgets (
    workflow_run_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    deadline timestamp without time zone NOT NULL,
    human_pause_started_at timestamp without time zone,
    version integer NOT NULL
);

ALTER TABLE ONLY public.external_agent_commands
    ADD CONSTRAINT external_agent_command_key_uq UNIQUE (tenant_id, command_key);

ALTER TABLE ONLY public.external_agent_commands
    ADD CONSTRAINT external_agent_commands_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_agent_connection_revisions
    ADD CONSTRAINT external_agent_connection_revisions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_agent_context_slots
    ADD CONSTRAINT external_agent_context_slots_pkey PRIMARY KEY (key);

ALTER TABLE ONLY public.external_agent_data_tombstones
    ADD CONSTRAINT external_agent_data_tombstones_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_agent_file_leases
    ADD CONSTRAINT external_agent_file_leases_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_agent_heads
    ADD CONSTRAINT external_agent_heads_pkey PRIMARY KEY (agent_id);

ALTER TABLE ONLY public.external_agent_invocations
    ADD CONSTRAINT external_agent_invocation_request_uq UNIQUE (tenant_id, request_key);

ALTER TABLE ONLY public.external_agent_invocations
    ADD CONSTRAINT external_agent_invocations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_agent_operations
    ADD CONSTRAINT external_agent_operation_key_uq UNIQUE (tenant_id, actor_id, kind, idempotency_key);

ALTER TABLE ONLY public.external_agent_operations
    ADD CONSTRAINT external_agent_operations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_agent_file_leases
    ADD CONSTRAINT external_agent_stored_part_uq UNIQUE (invocation_id, artifact_id, part_index);

ALTER TABLE ONLY public.external_agent_trace_deliveries
    ADD CONSTRAINT external_agent_trace_deliveries_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_agent_trace_receipts
    ADD CONSTRAINT external_agent_trace_receipts_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_agent_trace_records
    ADD CONSTRAINT external_agent_trace_records_pkey PRIMARY KEY (invocation_id);

ALTER TABLE ONLY public.external_agent_trace_steps
    ADD CONSTRAINT external_agent_trace_steps_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_agent_trace_targets
    ADD CONSTRAINT external_agent_trace_targets_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_agent_trace_usage_summaries
    ADD CONSTRAINT external_agent_trace_usage_summaries_pkey PRIMARY KEY (invocation_id);

ALTER TABLE ONLY public.external_agent_tracing_configs
    ADD CONSTRAINT external_agent_tracing_configs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_agent_verifications
    ADD CONSTRAINT external_agent_verifications_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.external_agent_data_tombstones
    ADD CONSTRAINT external_data_tombstone_uq UNIQUE (tenant_id, owner_kind, owner_id);

ALTER TABLE ONLY public.external_agent_tracing_configs
    ADD CONSTRAINT external_trace_config_uq UNIQUE (tenant_id, agent_id, provider);

ALTER TABLE ONLY public.external_agent_trace_deliveries
    ADD CONSTRAINT external_trace_delivery_uq UNIQUE (tenant_id, delivery_key);

ALTER TABLE ONLY public.external_agent_trace_receipts
    ADD CONSTRAINT external_trace_receipt_uq UNIQUE (tenant_id, invocation_id, receipt_key);

ALTER TABLE ONLY public.external_agent_trace_steps
    ADD CONSTRAINT external_trace_step_uq UNIQUE (tenant_id, invocation_id, step_key);

ALTER TABLE ONLY public.external_agent_trace_targets
    ADD CONSTRAINT external_trace_target_uq UNIQUE (tenant_id, invocation_id, target_kind, target_id);

ALTER TABLE ONLY public.external_workflow_budgets
    ADD CONSTRAINT external_workflow_budgets_pkey PRIMARY KEY (workflow_run_id);

CREATE INDEX external_agent_command_due_idx ON public.external_agent_commands USING btree (state, next_run_at);

CREATE INDEX external_agent_command_invocation_idx ON public.external_agent_commands USING btree (tenant_id, invocation_id, kind);

CREATE INDEX external_agent_command_io_capacity_idx ON public.external_agent_commands USING btree (tenant_id, state, kind, lease_until);

CREATE INDEX external_agent_command_publish_idx ON public.external_agent_commands USING btree (state, publish_after, next_run_at);

CREATE INDEX external_agent_context_conversation_idx ON public.external_agent_context_slots USING btree (tenant_id, conversation_id);

CREATE INDEX external_agent_file_lease_expiry_idx ON public.external_agent_file_leases USING btree (expires_at, released_at);

CREATE INDEX external_agent_head_tenant_enabled_idx ON public.external_agent_heads USING btree (tenant_id, enabled, deleted_at);

CREATE INDEX external_agent_invocation_app_time_idx ON public.external_agent_invocations USING btree (tenant_id, agent_id, app_id, dispatched_at);

CREATE INDEX external_agent_invocation_asset_time_idx ON public.external_agent_invocations USING btree (tenant_id, agent_id, dispatched_at);

CREATE INDEX external_agent_invocation_execution_idx ON public.external_agent_invocations USING btree (tenant_id, execution_key, sequence);

CREATE INDEX external_agent_invocation_local_budget_idx ON public.external_agent_invocations USING btree (local_state, logical_deadline);

CREATE INDEX external_agent_invocation_retention_idx ON public.external_agent_invocations USING btree (retention_expires_at, test_expires_at);

CREATE INDEX external_agent_invocation_run_idx ON public.external_agent_invocations USING btree (tenant_id, workflow_run_id, node_execution_id);

CREATE INDEX external_agent_revision_owner_idx ON public.external_agent_connection_revisions USING btree (tenant_id, agent_id, created_at);

CREATE INDEX external_agent_trace_owner_idx ON public.external_agent_trace_records USING btree (tenant_id, agent_id, created_at);

CREATE INDEX external_agent_verification_expiry_idx ON public.external_agent_verifications USING btree (expires_at);

CREATE INDEX external_trace_delivery_due_idx ON public.external_agent_trace_deliveries USING btree (state, next_attempt_at);

CREATE INDEX external_trace_delivery_invocation_idx ON public.external_agent_trace_deliveries USING btree (tenant_id, invocation_id);
END
$external$;
