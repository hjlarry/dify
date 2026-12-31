-- Additional existing 1.21.1 tables outside the core schema extract.
-- For sqlc and disposable integration tests only. Never apply to an installation.
-- api/migrations/versions/64b051264f32_init.py and api/models/account.py
CREATE TABLE public.invitation_codes (
    id serial NOT NULL,
    batch varchar(255) NOT NULL,
    code varchar(32) NOT NULL,
    status varchar(16) DEFAULT 'unused' NOT NULL,
    used_at timestamp,
    used_by_tenant_id uuid,
    used_by_account_id uuid,
    deprecated_at timestamp,
    created_at timestamp DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    CONSTRAINT invitation_code_pkey PRIMARY KEY (id)
);
CREATE INDEX invitation_codes_batch_idx ON public.invitation_codes(batch);
CREATE INDEX invitation_codes_code_idx ON public.invitation_codes(code,status);

-- api/models/model.py AppStar
CREATE TABLE public.app_stars (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    account_id uuid NOT NULL,
    created_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT app_star_pkey PRIMARY KEY (id),
    CONSTRAINT app_star_tenant_account_app_unique UNIQUE (tenant_id,account_id,app_id)
);
CREATE INDEX app_star_tenant_account_idx ON public.app_stars (tenant_id,account_id);
CREATE INDEX app_star_app_idx ON public.app_stars (app_id);

-- api/models/skill.py and api/models/knowledge_fs.py. The application
-- stores tag links, not the external KnowledgeFS service's content.
CREATE TABLE public.skills (
    id uuid NOT NULL PRIMARY KEY,
    tenant_id uuid NOT NULL,
    name varchar(64) NOT NULL,
    display_name varchar(128) NOT NULL,
    icon varchar(16) NOT NULL,
    description varchar(1024) NOT NULL,
    name_manually_edited boolean NOT NULL,
    visibility varchar(32) NOT NULL,
    latest_published_version_id uuid,
    created_by uuid,
    updated_by uuid,
    created_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT skill_tenant_name_unique UNIQUE (tenant_id,name)
);
CREATE TABLE public.knowledge_fs_space_tag_bindings (
    id uuid NOT NULL PRIMARY KEY,
    tenant_id uuid NOT NULL,
    control_space_id uuid NOT NULL,
    tag_id uuid NOT NULL REFERENCES public.tags(id) ON DELETE CASCADE,
    created_by uuid NOT NULL,
    created_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT kfs_space_tag_binding_identity_uq UNIQUE (tenant_id,control_space_id,tag_id)
);

-- api/migrations/versions/2026_05_19_1000-f8b6b7e9c421_add_agent_config_version_revisions.py
CREATE TABLE public.agent_config_revisions (
    id uuid NOT NULL PRIMARY KEY,
    tenant_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    previous_snapshot_id uuid,
    current_snapshot_id uuid NOT NULL,
    revision integer NOT NULL,
    operation varchar(64) NOT NULL,
    summary text,
    version_note text,
    created_by uuid,
    created_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT agent_config_revision_agent_revision_unique UNIQUE (agent_id,revision)
);
CREATE INDEX agent_config_revision_tenant_agent_created_at_idx ON public.agent_config_revisions (tenant_id,agent_id,created_at);
CREATE INDEX agent_config_revision_tenant_current_snapshot_created_at_idx ON public.agent_config_revisions (tenant_id,current_snapshot_id,created_at);

-- api/models/provider.py: TenantPreferredModelProvider
CREATE TABLE public.tenant_preferred_model_providers (
    id uuid NOT NULL PRIMARY KEY,
    tenant_id uuid NOT NULL,
    provider_name varchar(255) NOT NULL,
    preferred_provider_type varchar(40) NOT NULL,
    created_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL
);
CREATE INDEX tenant_preferred_model_provider_tenant_provider_idx ON public.tenant_preferred_model_providers (tenant_id,provider_name);

-- api/models/account.py TenantPluginPermission, present in 1.21.1.
CREATE TABLE public.account_plugin_permissions (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL UNIQUE,
    install_permission character varying(16) NOT NULL,
    debug_permission character varying(16) NOT NULL
);

-- api/models/tools.py, credential clients are stored separately from tool connections.
CREATE TABLE public.tool_oauth_tenant_clients (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    plugin_id character varying(255) NOT NULL,
    provider character varying(255) NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    encrypted_oauth_params text NOT NULL,
    UNIQUE (tenant_id,plugin_id,provider)
);
CREATE TABLE public.tool_oauth_system_clients (
    id uuid PRIMARY KEY,
    plugin_id character varying(512) NOT NULL,
    provider character varying(255) NOT NULL,
    encrypted_oauth_params text NOT NULL,
    UNIQUE (plugin_id,provider)
);

-- api/models/knowledge_fs.py KnowledgeFSControlSpace. Local registration
-- fields needed for workspace key grants and access to the external service.
CREATE TABLE public.knowledge_fs_control_spaces (
    id uuid NOT NULL PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenants(id),
    owner_account_id uuid NOT NULL,
    provisioning_key varchar(255) NOT NULL UNIQUE,
    knowledge_space_id uuid,
    knowledge_space_revision bigint NOT NULL DEFAULT 0,
    lifecycle_operation_id uuid,
    deletion_irreversible_at timestamp,
    last_error_code varchar(255),
    last_error_message text,
    icon_background varchar(7) NOT NULL DEFAULT '#F0F9FF',
    visibility varchar(32) NOT NULL DEFAULT 'only_me',
    state varchar(32) NOT NULL DEFAULT 'provisioning',
    resource_version bigint NOT NULL DEFAULT 0,
    created_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    UNIQUE (tenant_id, id)
);

-- api/models/dataset.py ExternalKnowledgeApis and ExternalKnowledgeBindings
CREATE TABLE public.external_knowledge_apis (
    id uuid NOT NULL PRIMARY KEY,
    name varchar(255) NOT NULL,
    description varchar(255) NOT NULL,
    tenant_id uuid NOT NULL,
    settings text,
    created_by uuid NOT NULL,
    created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by uuid,
    updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE public.external_knowledge_bindings (
    id uuid NOT NULL PRIMARY KEY,
    tenant_id uuid NOT NULL,
    external_knowledge_api_id uuid NOT NULL,
    dataset_id uuid NOT NULL,
    external_knowledge_id varchar(512) NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by uuid,
    updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- ToolFile in api/models/tools.py (4823da1d26cf, 1787fbae959a,
-- bbadea11becb, 6ef794ace1e2 and bcb16993f42e).
CREATE TABLE public.tool_files (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    user_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    conversation_id uuid,
    file_key varchar(255) NOT NULL,
    mimetype varchar(255) NOT NULL,
    original_url varchar(2048),
    name varchar(255) NOT NULL,
    size integer NOT NULL,
    agent_run_id uuid,
    CONSTRAINT tool_file_pkey PRIMARY KEY (id)
);
CREATE INDEX tool_file_conversation_id_idx ON public.tool_files (conversation_id);
CREATE INDEX tool_file_owner_idx ON public.tool_files (tenant_id,user_id);
CREATE INDEX tool_file_agent_run_idx ON public.tool_files (tenant_id,agent_run_id);

-- models/oauth.py DatasourceProvider (AdjustedJSON is jsonb on PostgreSQL).
CREATE TABLE datasource_providers (
    id uuid PRIMARY KEY, tenant_id uuid NOT NULL, name varchar(255) NOT NULL,
    provider varchar(128) NOT NULL, plugin_id varchar(255) NOT NULL, auth_type varchar(255) NOT NULL,
    encrypted_credentials jsonb NOT NULL, user_id uuid, avatar_url text,
    is_default boolean NOT NULL, expires_at integer NOT NULL, visibility varchar(40) NOT NULL,
    created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (tenant_id,plugin_id,provider,name)
);

-- models/dataset.py DatasetAutoDisableLog
CREATE TABLE dataset_auto_disable_logs(
 id uuid PRIMARY KEY,tenant_id uuid NOT NULL,dataset_id uuid NOT NULL,document_id uuid NOT NULL,
 notified boolean NOT NULL,created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- models/oauth.py DatasourceOauthParamConfig and DatasourceOauthTenantParamConfig
CREATE TABLE datasource_oauth_params (
 id uuid PRIMARY KEY, plugin_id varchar(255) NOT NULL,provider varchar(128) NOT NULL,
 system_credentials jsonb NOT NULL,UNIQUE(plugin_id,provider)
);
CREATE TABLE datasource_oauth_tenant_params (
 id uuid PRIMARY KEY,tenant_id uuid NOT NULL,plugin_id varchar(255) NOT NULL,provider varchar(128) NOT NULL,
 client_params jsonb NOT NULL,enabled boolean NOT NULL,created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
 updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,UNIQUE(tenant_id,plugin_id,provider)
);

-- api/models/source.py and 7b45942e39bb_add_api_key_auth_binding.py
CREATE TABLE data_source_oauth_bindings (
 id uuid PRIMARY KEY, tenant_id uuid NOT NULL, provider varchar(255) NOT NULL,
 access_token varchar(255) NOT NULL, source_info jsonb NOT NULL,
 created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
 disabled boolean
);

CREATE TABLE data_source_api_key_auth_bindings (
 id uuid PRIMARY KEY, tenant_id uuid NOT NULL, category varchar(255) NOT NULL,
 provider varchar(255) NOT NULL, credentials text, disabled boolean,
 created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- api/models/dataset.py Whitelist, used only for legacy vector routing.
CREATE TABLE whitelists (
 id uuid PRIMARY KEY, tenant_id uuid, category varchar(255) NOT NULL,
 created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- File ownership projections. api/models/{knowledge_fs,agent}.py
CREATE TABLE public.knowledge_fs_upgrade_jobs (
    tenant_id uuid NOT NULL,
    old_dataset_id uuid NOT NULL,
    requested_by_account_id uuid NOT NULL,
    owner_account_id uuid NOT NULL,
    idempotency_key character varying(255) NOT NULL,
    snapshot_at timestamp without time zone NOT NULL,
    config_snapshot json NOT NULL,
    permission_snapshot json NOT NULL,
    app_binding_snapshot json NOT NULL,
    tag_ids_snapshot json NOT NULL,
    status character varying(16) DEFAULT 'queued'::character varying NOT NULL,
    stage character varying(32) DEFAULT 'validating'::character varying NOT NULL,
    new_control_space_id uuid,
    resolved_configuration json,
    total_documents integer DEFAULT 0 NOT NULL,
    completed_documents integer DEFAULT 0 NOT NULL,
    total_sources integer DEFAULT 0 NOT NULL,
    completed_sources integer DEFAULT 0 NOT NULL,
    attempt_count integer DEFAULT 0 NOT NULL,
    celery_task_id character varying(255),
    last_error_code character varying(128),
    last_error_message text,
    completed_at timestamp without time zone,
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    reconciliation_task_id character varying(255),
    reconciliation_started_at timestamp without time zone,
    reconciliation_lease_expires_at timestamp without time zone,
    CONSTRAINT knowledge_fs_upgrade_jobs_kfs_upgrade_job_attempt_count_324f CHECK ((attempt_count >= 0)),
    CONSTRAINT knowledge_fs_upgrade_jobs_kfs_upgrade_job_document_done_5c17 CHECK ((completed_documents >= 0)),
    CONSTRAINT knowledge_fs_upgrade_jobs_kfs_upgrade_job_document_tota_b0ec CHECK ((total_documents >= 0)),
    CONSTRAINT knowledge_fs_upgrade_jobs_kfs_upgrade_job_source_done_ck_check CHECK ((completed_sources >= 0)),
    CONSTRAINT knowledge_fs_upgrade_jobs_kfs_upgrade_job_source_total_ck_check CHECK ((total_sources >= 0))
);
ALTER TABLE ONLY public.knowledge_fs_upgrade_jobs
    ADD CONSTRAINT kfs_upgrade_job_idempotency_uq UNIQUE (tenant_id, idempotency_key);
ALTER TABLE ONLY public.knowledge_fs_upgrade_jobs
    ADD CONSTRAINT kfs_upgrade_job_pkey PRIMARY KEY (id);
CREATE TABLE public.knowledge_fs_upgrade_file_leases (
    job_id uuid NOT NULL,
    old_upload_file_id uuid NOT NULL,
    status character varying(16) DEFAULT 'active'::character varying NOT NULL,
    expires_at timestamp without time zone NOT NULL,
    released_at timestamp without time zone,
    cleanup_requested_at timestamp without time zone,
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.knowledge_fs_upgrade_file_leases
    ADD CONSTRAINT kfs_upgrade_file_lease_identity_uq UNIQUE (job_id, old_upload_file_id);
ALTER TABLE ONLY public.knowledge_fs_upgrade_file_leases
    ADD CONSTRAINT kfs_upgrade_file_lease_pkey PRIMARY KEY (id);
CREATE TABLE public.agent_config_drafts (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    draft_type character varying(32) NOT NULL,
    account_id uuid,
    draft_owner_key character varying(255) NOT NULL,
    base_snapshot_id uuid,
    config_snapshot text NOT NULL,
    created_by uuid,
    updated_by uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    home_snapshot_id uuid,
    agent_workspace_binding_id uuid
);

-- api/models/dataset.py (TidbAuthBinding)
CREATE TABLE public.tidb_auth_bindings (
    id uuid PRIMARY KEY,tenant_id uuid,cluster_id varchar(255) NOT NULL,cluster_name varchar(255) NOT NULL,
    active boolean NOT NULL DEFAULT false,status varchar(255) NOT NULL DEFAULT 'CREATING',
    account varchar(255) NOT NULL,password varchar(255) NOT NULL,qdrant_endpoint varchar(512),
    created_at timestamp NOT NULL DEFAULT current_timestamp
);

-- Read-side projections of Dify's existing KnowledgeFS authorization data.
-- api/models/knowledge_fs.py and api/models/knowledge_fs_cutover.py.
CREATE TABLE public.knowledge_fs_upgrade_documents (
    job_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    old_document_id uuid NOT NULL,
    name character varying(255) NOT NULL,
    data_source_type character varying(32) NOT NULL,
    data_source_info json NOT NULL,
    metadata_snapshot json NOT NULL,
    desired_enabled boolean NOT NULL,
    legacy_archived boolean NOT NULL,
    legacy_indexing_status character varying(32) NOT NULL,
    legacy_display_status character varying(32),
    old_upload_file_id uuid,
    source_key character varying(255),
    status character varying(16) DEFAULT 'pending'::character varying NOT NULL,
    staged_upload_id uuid,
    new_document_asset_id uuid,
    new_logical_document_id uuid,
    compilation_job_id uuid,
    state_reconcile_attempt_count integer DEFAULT 0 NOT NULL,
    state_reconciled_at timestamp without time zone,
    state_reconcile_error text,
    last_error_code character varying(128),
    last_error_message text,
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    availability_reconciled_at timestamp without time zone,
    CONSTRAINT knowledge_fs_upgrade_documents_kfs_upgrade_document_rec_2bcb CHECK ((state_reconcile_attempt_count >= 0))
);
ALTER TABLE ONLY public.knowledge_fs_upgrade_documents
    ADD CONSTRAINT kfs_upgrade_document_identity_uq UNIQUE (job_id, old_document_id);
ALTER TABLE ONLY public.knowledge_fs_upgrade_documents
    ADD CONSTRAINT kfs_upgrade_document_pkey PRIMARY KEY (id);
CREATE TABLE public.knowledge_fs_migration_issues (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    ledger_id uuid NOT NULL,
    issue_key character varying(255) NOT NULL,
    kind character varying(48) NOT NULL,
    status character varying(32) DEFAULT 'open'::character varying NOT NULL,
    resource_type character varying(64),
    resource_id character varying(255),
    details json NOT NULL,
    approved_by_account_id uuid,
    approved_at timestamp without time zone,
    resolved_by_account_id uuid,
    resolved_at timestamp without time zone,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
CREATE TABLE public.knowledge_fs_shadow_authorization_diffs (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    ledger_id uuid NOT NULL,
    diff_key character varying(255) NOT NULL,
    control_space_id uuid,
    principal character varying(255) NOT NULL,
    legacy_allowed boolean,
    dify_allowed boolean NOT NULL,
    decision character varying(32) NOT NULL,
    reason text NOT NULL,
    observed_revision json NOT NULL,
    status character varying(32) NOT NULL,
    approved_by_account_id uuid,
    approved_at timestamp without time zone,
    resolved_by_account_id uuid,
    resolved_at timestamp without time zone,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    current_evidence_digest character varying(71) NOT NULL,
    last_observed_at timestamp without time zone NOT NULL,
    row_version bigint DEFAULT 0 NOT NULL
);
CREATE TABLE public.knowledge_fs_migration_quarantine (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    ledger_id uuid NOT NULL,
    source_kind character varying(32) NOT NULL,
    source_id character varying(255) NOT NULL,
    reason_code character varying(64) NOT NULL,
    disposition character varying(32) NOT NULL,
    details json NOT NULL,
    resolved_at timestamp without time zone,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    resolved_by_operator character varying(255),
    resolved_by_account_id uuid,
    evidence json,
    row_version bigint DEFAULT 0 NOT NULL
);
CREATE TABLE public.knowledge_fs_workspace_cutover_ledgers (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    phase character varying(32) DEFAULT 'inventory'::character varying NOT NULL,
    source_revision_watermark json NOT NULL,
    final_revision_watermark json,
    applied_revision_watermark json NOT NULL,
    source_task_watermark bigint DEFAULT 0 NOT NULL,
    final_task_watermark bigint,
    applied_task_watermark bigint DEFAULT 0 NOT NULL,
    freeze_at timestamp without time zone,
    cutover_at timestamp without time zone,
    rolled_back_at timestamp without time zone,
    rollback_cutoff_at timestamp without time zone,
    observation_started_at timestamp without time zone,
    observation_window_ends_at timestamp without time zone,
    observation_completed_at timestamp without time zone,
    maximum_task_expires_at timestamp without time zone,
    irreversible_cleanup_at timestamp without time zone,
    product_routes_enabled boolean DEFAULT false NOT NULL,
    capability_v2_enabled boolean DEFAULT false NOT NULL,
    integrated_mode_enabled boolean DEFAULT false NOT NULL,
    legacy_acl_read_only boolean DEFAULT false NOT NULL,
    smoke_results json,
    legacy_dependency_report json,
    legacy_dependency_checked_at timestamp without time zone,
    legacy_dependency_ready boolean DEFAULT false NOT NULL,
    cas_version bigint DEFAULT 0 NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    shadow_started_at timestamp without time zone,
    shadow_completed_at timestamp without time zone,
    shadow_evidence_digest character varying(71),
    shadow_observation_count bigint DEFAULT 0 NOT NULL,
    shadow_window_started_at timestamp without time zone,
    shadow_window_ended_at timestamp without time zone,
    shadow_traffic_zero boolean DEFAULT false NOT NULL,
    shadow_traffic_zero_evidence json,
    shadow_latest_observed_revision json,
    shadow_producer character varying(255),
    shadow_completed_by_operator character varying(255),
    shadow_completed_by_account_id uuid,
    remote_activation_id character varying(255),
    remote_activation_revision bigint,
    remote_activation_digest character varying(71),
    remote_activation_control_space_id uuid,
    remote_activation_activated_at timestamp without time zone,
    remote_activation_updated_at timestamp without time zone,
    remote_activation_acknowledged_at timestamp without time zone,
    remote_activation_applied boolean,
    remote_activation_replayed boolean,
    remote_freeze_id character varying(255),
    remote_freeze_revision bigint,
    remote_freeze_digest character varying(71),
    remote_freeze_task_watermark bigint,
    remote_freeze_control_space_id uuid,
    remote_freeze_frozen_at timestamp without time zone,
    remote_freeze_updated_at timestamp without time zone,
    remote_freeze_acknowledged_at timestamp without time zone,
    remote_freeze_applied boolean,
    remote_freeze_replayed boolean,
    UNIQUE (tenant_id)
);
CREATE TABLE public.knowledge_fs_authorization_revisions (
    id uuid PRIMARY KEY, tenant_id uuid NOT NULL, control_space_id uuid NOT NULL,
    membership_epoch bigint NOT NULL, space_acl_epoch bigint NOT NULL, external_access_epoch bigint NOT NULL,
    content_policy_revision bigint NOT NULL, revoke_sequence bigint NOT NULL,
    updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE (tenant_id,control_space_id)
);
CREATE TABLE public.knowledge_fs_control_space_permissions (
    id uuid PRIMARY KEY, tenant_id uuid NOT NULL, control_space_id uuid NOT NULL,
    account_id uuid NOT NULL, role varchar(32) NOT NULL, status varchar(32) NOT NULL DEFAULT 'active',
    revision bigint NOT NULL DEFAULT 0, granted_by_account_id uuid, revoked_at timestamp,
    revoked_by_account_id uuid, created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(tenant_id,control_space_id,account_id)
);
CREATE TABLE public.knowledge_fs_external_access_policies (
    id uuid PRIMARY KEY, tenant_id uuid NOT NULL, control_space_id uuid NOT NULL,
    service_api_enabled boolean DEFAULT false NOT NULL, agent_enabled boolean DEFAULT false NOT NULL,
    workflow_enabled boolean DEFAULT false NOT NULL, mcp_enabled boolean DEFAULT false NOT NULL,
    revision bigint DEFAULT 0 NOT NULL, updated_by_account_id uuid,
    created_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL, updated_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    personal_agent_enabled boolean DEFAULT true NOT NULL, UNIQUE(tenant_id,control_space_id)
);
CREATE TABLE public.app_knowledge_fs_space_joins (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    control_space_id uuid NOT NULL,
    app_id uuid NOT NULL,
    join_type character varying(32) NOT NULL,
    status character varying(32) DEFAULT 'active'::character varying NOT NULL,
    revision bigint DEFAULT 0 NOT NULL,
    created_by_account_id uuid,
    revoked_at timestamp without time zone,
    revoked_by_account_id uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT app_knowledge_fs_space_joins_app_kfs_space_join_revisio_287c CHECK ((revision >= 0))
);
ALTER TABLE ONLY public.app_knowledge_fs_space_joins
    ADD CONSTRAINT app_kfs_space_join_identity_uq UNIQUE (tenant_id, app_id, control_space_id, join_type);

ALTER TABLE ONLY public.app_knowledge_fs_space_joins
    ADD CONSTRAINT app_kfs_space_join_pkey PRIMARY KEY (id);

CREATE TABLE public.knowledge_fs_capability_issuance_reservations (
    id uuid PRIMARY KEY, tenant_id uuid NOT NULL, control_space_id uuid NOT NULL, grant_id uuid NOT NULL,
    trace_id varchar(128) NOT NULL, subject varchar(255) NOT NULL, caller_kind varchar(32) NOT NULL,
    request_summary json NOT NULL, status varchar(16) NOT NULL, issued_at timestamp, token_expires_at timestamp,
    failed_at timestamp, failure_code varchar(128), cleanup_after timestamp, row_version bigint NOT NULL,
    created_at timestamp NOT NULL, updated_at timestamp NOT NULL, UNIQUE(tenant_id,grant_id)
);
CREATE TABLE public.knowledge_fs_capability_issuance_audits (
    id uuid PRIMARY KEY, tenant_id uuid NOT NULL, control_space_id uuid, trace_id varchar(128) NOT NULL,
    jti_hash varchar(80) NOT NULL, claims_summary json NOT NULL, created_at timestamp NOT NULL, updated_at timestamp NOT NULL
);

-- api/migrations/versions/2026_12_25_0137-bcb16993f42e_add_agent_call_schema.py
ALTER TABLE public.workflow_runs ADD COLUMN agent_calls_closed_at timestamp;
CREATE TABLE public.agent_call_parent_runs (
    id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    app_id UUID NOT NULL,
    root_run_id UUID NOT NULL,
    parent_agent_id UUID NOT NULL,
    principal_kind VARCHAR(32) NOT NULL,
    principal_id UUID NOT NULL,
    surface VARCHAR(32) NOT NULL,
    deadline_at timestamp NOT NULL,
    conversation_id UUID,
    workflow_run_id UUID,
    parent_node_execution_id UUID,
    parent_call_id UUID,
    closed_at timestamp,
    config JSONB,
    native_run_id UUID,
    app_task_id UUID,
    source_message_id UUID,
    trace_run_id UUID,
    trace_invocation_id UUID,
    trace_capture_agent BOOLEAN,
    trace_capture_content BOOLEAN,
    output_sealed_at timestamp,
    CONSTRAINT agent_call_parent_runs_pkey PRIMARY KEY (id)
);

CREATE INDEX agent_call_parent_root_idx ON public.agent_call_parent_runs (tenant_id, root_run_id);

CREATE INDEX agent_call_parent_ancestor_idx ON public.agent_call_parent_runs (tenant_id, parent_call_id);

CREATE UNIQUE INDEX agent_call_parent_native_run_uq ON public.agent_call_parent_runs (native_run_id);

CREATE INDEX agent_call_parent_app_task_idx ON public.agent_call_parent_runs (tenant_id, app_id, app_task_id);

CREATE TABLE public.agent_call_contexts (
    id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    app_id UUID NOT NULL,
    parent_agent_id UUID NOT NULL,
    principal_kind VARCHAR(32) NOT NULL,
    principal_id UUID NOT NULL,
    surface VARCHAR(32) NOT NULL,
    target_kind VARCHAR(32) NOT NULL,
    target_id UUID NOT NULL,
    conversation_id UUID,
    workflow_run_id UUID,
    parent_node_execution_id UUID,
    snapshot_id VARCHAR(255),
    active_call_id UUID,
    generation INTEGER NOT NULL,
    last_checkpoint_call_id UUID,
    native_checkpoint_fingerprint VARCHAR(64),
    CONSTRAINT agent_call_contexts_pkey PRIMARY KEY (id)
);

CREATE INDEX agent_call_context_conversation_idx ON public.agent_call_contexts (tenant_id, app_id, conversation_id);

CREATE INDEX agent_call_context_node_idx ON public.agent_call_contexts (tenant_id, workflow_run_id, parent_node_execution_id);

CREATE TABLE public.agent_calls (
    id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    parent_run_id UUID NOT NULL,
    root_run_id UUID NOT NULL,
    target_kind VARCHAR(32) NOT NULL,
    target_id UUID NOT NULL,
    idempotency_digest VARCHAR(64) NOT NULL,
    request_fingerprint VARCHAR(64) NOT NULL,
    status VARCHAR(32) NOT NULL,
    context_id UUID,
    context_generation INTEGER,
    previous_call_id UUID,
    snapshot_id VARCHAR(255),
    input_data JSONB,
    material_ids JSONB NOT NULL,
    dispatch_token UUID,
    execution_ref VARCHAR(255),
    stop_requested_at timestamp,
    stop_confirmed_at timestamp,
    terminal_key VARCHAR(255),
    terminal_fingerprint VARCHAR(64),
    terminal_reason VARCHAR(96),
    output_data JSONB,
    terminal_at timestamp,
    delivery_token UUID,
    delivery_offered_at timestamp,
    delivery_consumed_at timestamp,
    delivery_checkpoint VARCHAR(255),
    created_at timestamp NOT NULL,
    output_format VARCHAR(32),
    deadline_at timestamp,
    wait_ended_at timestamp,
    wait_ended_reason VARCHAR(96),
    stop_requested_reason VARCHAR(96),
    stop_confirmed_source VARCHAR(96),
    last_execution_state VARCHAR(96),
    terminal_message_sequence INTEGER,
    dispatch_lease_until timestamp,
    capacity_parent_call_id UUID,
    next_poll_at timestamp,
    poll_token UUID,
    event_cursor VARCHAR(255),
    cancel_dispatched_at timestamp,
    external_supplement_sequence INTEGER,
    log_input JSONB,
    log_output JSONB,
    task_name VARCHAR(64),
    output_file_slots JSONB,
    input_closed_sequence INTEGER,
    input_closed_at timestamp,
    CONSTRAINT agent_calls_pkey PRIMARY KEY (id),
    CONSTRAINT agent_call_admission_key_uq UNIQUE (tenant_id, parent_run_id, idempotency_digest)
);

CREATE INDEX agent_call_parent_created_idx ON public.agent_calls (tenant_id, parent_run_id, created_at);

CREATE INDEX agent_call_root_created_idx ON public.agent_calls (tenant_id, root_run_id, created_at);

CREATE INDEX agent_call_context_created_idx ON public.agent_calls (tenant_id, context_id, created_at);

CREATE INDEX agent_call_queue_order_idx ON public.agent_calls (tenant_id, status, created_at, id);

CREATE INDEX agent_call_borrower_idx ON public.agent_calls (tenant_id, capacity_parent_call_id, dispatch_lease_until);

CREATE INDEX agent_call_poll_due_idx ON public.agent_calls (target_kind, status, next_poll_at, id);

CREATE INDEX agent_call_dispatch_due_idx ON public.agent_calls (target_kind, status, dispatch_lease_until, id);

CREATE TABLE public.agent_call_messages (
    id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    call_id UUID NOT NULL,
    sequence INTEGER NOT NULL,
    message_key VARCHAR(255) NOT NULL,
    message_key_digest VARCHAR(64) NOT NULL,
    fingerprint VARCHAR(64) NOT NULL,
    kind VARCHAR(32) NOT NULL,
    payload JSONB,
    created_at timestamp NOT NULL,
    material_ids JSONB,
    log_payload JSONB,
    question_seen_at timestamp,
    question_sequence INTEGER,
    unavailable BOOLEAN DEFAULT false NOT NULL,
    CONSTRAINT agent_call_messages_pkey PRIMARY KEY (id),
    CONSTRAINT agent_call_message_sequence_uq UNIQUE (tenant_id, call_id, sequence),
    CONSTRAINT agent_call_message_key_uq UNIQUE (tenant_id, call_id, message_key_digest)
);

CREATE TABLE public.agent_call_files (
    id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    call_id UUID NOT NULL,
    file_id UUID NOT NULL,
    name VARCHAR(255) NOT NULL,
    mime_type VARCHAR(255) NOT NULL,
    size INTEGER NOT NULL,
    source_url VARCHAR(2048),
    created_at timestamp NOT NULL,
    PRIMARY KEY (id),
    CONSTRAINT agent_call_file_owner_uq UNIQUE (tenant_id, call_id, file_id)
);

CREATE INDEX agent_call_file_lookup_idx ON public.agent_call_files (tenant_id, file_id);

CREATE TABLE public.agent_call_execution_usage (
    tenant_id UUID NOT NULL,
    execution_id UUID NOT NULL,
    call_id UUID NOT NULL,
    prompt_tokens BIGINT NOT NULL,
    completion_tokens BIGINT NOT NULL,
    total_tokens BIGINT NOT NULL,
    cost NUMERIC(38, 18),
    currency VARCHAR(16),
    PRIMARY KEY (tenant_id, execution_id)
);

-- api/migrations/versions/2026_08_24_1052-a4f8d2c9e1b0_add_workspace_skill_management.py
CREATE TABLE public.agent_skill_binding_snapshots (
    id uuid PRIMARY KEY, tenant_id uuid NOT NULL, agent_id uuid NOT NULL, config_snapshot_id uuid NOT NULL,
    skill_id uuid NOT NULL, priority integer NOT NULL, created_by uuid,
    created_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL, updated_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    UNIQUE(tenant_id,agent_id,config_snapshot_id,skill_id),
    UNIQUE(tenant_id,agent_id,config_snapshot_id,priority)
);
CREATE INDEX agent_skill_binding_snapshots_agent_snapshot_idx ON public.agent_skill_binding_snapshots(tenant_id,agent_id,config_snapshot_id);

-- Dify 1.21.1 migration 6ef794ace1e2. Revisions are shared with existing WebApps.
CREATE TABLE public.end_user_connection_revisions (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    fingerprint varchar(64) NOT NULL,
    snapshot text NOT NULL,
    created_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT end_user_connection_revision_content_key UNIQUE(tenant_id,app_id,fingerprint),
    CONSTRAINT end_user_connection_revision_scope_key UNIQUE(id,tenant_id,app_id)
);

-- api/migrations/versions/{3b18fea55204,03f98355ba0e}
CREATE TABLE public.tool_label_bindings (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tool_id varchar(64) NOT NULL,
    tool_type varchar(40) NOT NULL,
    label_name varchar(40) NOT NULL,
    CONSTRAINT tool_label_bind_pkey PRIMARY KEY (id),
    CONSTRAINT unique_tool_label_bind UNIQUE (tool_id, label_name)
);

-- api/migrations/versions/{8bcc02c9bd07,f6a7b8c9d012}
CREATE TABLE public.tenant_plugin_auto_upgrade_strategies (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    strategy_setting varchar(16) DEFAULT 'fix_only' NOT NULL,
    upgrade_time_of_day integer NOT NULL,
    upgrade_mode varchar(16) DEFAULT 'exclude' NOT NULL,
    exclude_plugins json NOT NULL,
    include_plugins json NOT NULL,
    created_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp DEFAULT CURRENT_TIMESTAMP NOT NULL,
    category varchar(32) DEFAULT 'tool' NOT NULL,
    CONSTRAINT tenant_plugin_auto_upgrade_strategy_pkey PRIMARY KEY (id),
    CONSTRAINT unique_tenant_plugin_auto_upgrade_strategy UNIQUE (tenant_id,category)
);

CREATE TABLE public.personal_access_tokens (
    id uuid NOT NULL,
    account_id uuid NOT NULL,
    name character varying(255) NOT NULL,
    secret_digest character varying(64) NOT NULL,
    secret_last_four character varying(4) NOT NULL,
    expires_at timestamp without time zone,
    revoked_at timestamp without time zone,
    last_used_at timestamp without time zone,
    resource_scope_mode character varying(16) NOT NULL,
    workspace_scope_mode character varying(16) NOT NULL,
    creation_key character varying(128),
    creation_fingerprint character varying(64),
    version integer NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT personal_access_tokens_pat_resource_scope_mode_check CHECK (((resource_scope_mode)::text = ANY ((ARRAY['all'::character varying, 'selected'::character varying, 'none'::character varying])::text[]))),
    CONSTRAINT personal_access_tokens_pat_version_check CHECK ((version >= 1)),
    CONSTRAINT personal_access_tokens_pat_workspace_scope_mode_check CHECK (((workspace_scope_mode)::text = ANY ((ARRAY['all'::character varying, 'selected'::character varying, 'none'::character varying])::text[])))
);
ALTER TABLE ONLY public.personal_access_tokens
    ADD CONSTRAINT personal_access_token_creation_unique UNIQUE (account_id, creation_key);
ALTER TABLE ONLY public.personal_access_tokens
    ADD CONSTRAINT personal_access_tokens_pkey PRIMARY KEY (id);
CREATE UNIQUE INDEX personal_access_token_digest_idx ON public.personal_access_tokens USING btree (secret_digest);

CREATE TABLE public.personal_access_token_resources (
    id uuid NOT NULL,
    token_id uuid NOT NULL,
    resource_id uuid NOT NULL,
    resource_type character varying(16) NOT NULL,
    workspace_id uuid NOT NULL,
    display_name_snapshot text NOT NULL,
    workspace_name_snapshot character varying(255) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT personal_access_token_resources_pat_resource_type_check CHECK (((resource_type)::text = ANY ((ARRAY['app'::character varying, 'dataset'::character varying, 'app_deployment'::character varying])::text[])))
);
ALTER TABLE ONLY public.personal_access_token_resources
    ADD CONSTRAINT personal_access_token_resource_unique UNIQUE (token_id, resource_type, resource_id);
ALTER TABLE ONLY public.personal_access_token_resources
    ADD CONSTRAINT personal_access_token_resources_pkey PRIMARY KEY (id);

CREATE TABLE public.personal_access_token_workspaces (
    id uuid NOT NULL,
    token_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    display_name_snapshot character varying(255) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.personal_access_token_workspaces
    ADD CONSTRAINT personal_access_token_workspace_unique UNIQUE (token_id, workspace_id);
ALTER TABLE ONLY public.personal_access_token_workspaces
    ADD CONSTRAINT personal_access_token_workspaces_pkey PRIMARY KEY (id);

CREATE TABLE public.oauth_access_tokens (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    subject_email character varying(255) NOT NULL,
    subject_issuer character varying(255),
    account_id uuid,
    client_id character varying(64) NOT NULL,
    device_label character varying(255) NOT NULL,
    prefix character varying(8) NOT NULL,
    token_hash character varying(64),
    created_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    last_used_at timestamp with time zone,
    expires_at timestamp with time zone NOT NULL,
    revoked_at timestamp with time zone,
    grant_id uuid
);
ALTER TABLE ONLY public.oauth_access_tokens
    ADD CONSTRAINT oauth_access_tokens_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.oauth_access_tokens
    ADD CONSTRAINT oauth_access_tokens_token_hash_key UNIQUE (token_hash);
ALTER TABLE ONLY public.oauth_access_tokens
    ADD CONSTRAINT fk_oauth_access_tokens_account_id FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE SET NULL;
CREATE UNIQUE INDEX uq_oauth_active_per_device ON public.oauth_access_tokens USING btree (subject_email, subject_issuer, client_id, device_label) WHERE (revoked_at IS NULL);

CREATE TABLE public.oauth_grants (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    tenant_id uuid,
    account_id uuid NOT NULL,
    resource character varying(255) NOT NULL,
    kind character varying(16) NOT NULL,
    name character varying(255) NOT NULL,
    scope character varying(255) NOT NULL,
    client_ref uuid,
    expires_at timestamp with time zone,
    revoked_at timestamp with time zone,
    last_used_at timestamp with time zone,
    token_hint character varying(8),
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT oauth_grants_oauth_grant_kind_ck_check CHECK (((kind)::text = ANY ((ARRAY['oauth'::character varying, 'personal'::character varying])::text[])))
);
ALTER TABLE ONLY public.oauth_grants
    ADD CONSTRAINT oauth_grant_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.oauth_grants
    ADD CONSTRAINT oauth_grant_account_fk FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;

CREATE TABLE public.oauth_refresh_tokens (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    grant_id uuid NOT NULL,
    token_hash character varying(64) NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    rotated_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);
ALTER TABLE ONLY public.oauth_refresh_tokens
    ADD CONSTRAINT oauth_refresh_token_hash_uq UNIQUE (token_hash);
ALTER TABLE ONLY public.oauth_refresh_tokens
    ADD CONSTRAINT oauth_refresh_token_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.oauth_refresh_tokens
    ADD CONSTRAINT oauth_refresh_token_grant_fk FOREIGN KEY (grant_id) REFERENCES public.oauth_grants(id) ON DELETE CASCADE;

-- api/migrations/versions/2026_11_20_1000-3d9a6f1c2b84_add_file_transfers.py
CREATE TABLE public.file_transfers (
    id uuid NOT NULL,
    owner_id character varying(64) NOT NULL,
    token_digest character varying(64) NOT NULL,
    direction character varying(8) NOT NULL,
    folder boolean NOT NULL,
    expires_at timestamp without time zone NOT NULL,
    name character varying(255),
    mime_type character varying(255),
    size bigint,
    sha256 character varying(64),
    received_at timestamp without time zone,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT file_transfers_file_transfer_direction_check CHECK (((direction)::text = ANY ((ARRAY['in'::character varying, 'out'::character varying])::text[])))
);
ALTER TABLE ONLY public.file_transfers
    ADD CONSTRAINT file_transfers_pkey PRIMARY KEY (id);
CREATE INDEX file_transfer_expires_idx ON public.file_transfers USING btree (expires_at);
CREATE INDEX file_transfer_owner_created_idx ON public.file_transfers USING btree (owner_id, created_at);

CREATE TABLE public.agent_skill_bindings (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    skill_id uuid NOT NULL,
    priority integer NOT NULL,
    created_by uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.agent_skill_bindings
    ADD CONSTRAINT agent_skill_binding_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.agent_skill_bindings
    ADD CONSTRAINT agent_skill_binding_priority_unique UNIQUE (tenant_id, agent_id, priority);
ALTER TABLE ONLY public.agent_skill_bindings
    ADD CONSTRAINT agent_skill_binding_unique UNIQUE (tenant_id, agent_id, skill_id);

CREATE TABLE public.message_chains (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    message_id uuid NOT NULL,
    type character varying(255) NOT NULL,
    input text,
    output text,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.message_chains
    ADD CONSTRAINT message_chain_pkey PRIMARY KEY (id);

CREATE TABLE public.tool_conversation_variables (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    user_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    conversation_id uuid NOT NULL,
    variables_str text NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL
);
ALTER TABLE ONLY public.tool_conversation_variables
    ADD CONSTRAINT tool_conversation_variables_pkey PRIMARY KEY (id);

CREATE TABLE public.app_connections (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    workflow_id uuid NOT NULL,
    node_id character varying(255) NOT NULL,
    end_user_id uuid NOT NULL,
    provider character varying(255) NOT NULL,
    connection_id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT app_connection_node_id_check CHECK (((char_length((node_id)::text) >= 1) AND (char_length((node_id)::text) <= 255)))
);
ALTER TABLE ONLY public.app_connections
    ADD CONSTRAINT app_connection_selection_key UNIQUE (app_id, end_user_id, node_id);
ALTER TABLE ONLY public.app_connections
    ADD CONSTRAINT app_connections_pkey PRIMARY KEY (id);

CREATE TABLE public.session_connections (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    workflow_id uuid NOT NULL,
    node_id character varying(255) NOT NULL,
    session_id uuid NOT NULL,
    provider character varying(255) NOT NULL,
    connection_id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT session_connection_node_id_check CHECK (((char_length((node_id)::text) >= 1) AND (char_length((node_id)::text) <= 255)))
);
ALTER TABLE ONLY public.session_connections
    ADD CONSTRAINT session_connection_selection_key UNIQUE (app_id, session_id, node_id);
ALTER TABLE ONLY public.session_connections
    ADD CONSTRAINT session_connections_pkey PRIMARY KEY (id);

CREATE TABLE public.application_trace_runs (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    source_kind character varying(16) NOT NULL,
    source_id uuid NOT NULL,
    provider character varying(32) NOT NULL,
    config_revision character varying(64) NOT NULL,
    provider_config json NOT NULL,
    trace_id character varying(32) NOT NULL,
    root_span_id character varying(16) NOT NULL,
    session_id character varying(255) NOT NULL,
    capture_content boolean NOT NULL,
    capture_agent boolean NOT NULL,
    state character varying(24) NOT NULL,
    outer_trace json,
    span_count integer NOT NULL,
    payload_bytes bigint NOT NULL,
    attempts integer NOT NULL,
    error_code character varying(96),
    trace_url text,
    provider_trace_id character varying(255),
    span_urls json NOT NULL,
    export_token uuid,
    export_started_at timestamp without time zone,
    export_heartbeat_at timestamp without time zone,
    next_attempt_at timestamp without time zone,
    accepted_at timestamp without time zone,
    terminal_at timestamp without time zone,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    call_capture_enabled boolean,
    call_capture_content boolean
);
ALTER TABLE ONLY public.application_trace_runs
    ADD CONSTRAINT application_trace_runs_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.application_trace_runs
    ADD CONSTRAINT application_trace_source_unique UNIQUE (tenant_id, app_id, source_kind, source_id);

CREATE TABLE public.application_trace_batches (
    id uuid NOT NULL,
    run_id uuid NOT NULL,
    invocation_id uuid NOT NULL,
    payload_hash character varying(64) NOT NULL,
    spans json NOT NULL,
    final boolean NOT NULL,
    created_at timestamp without time zone NOT NULL
);
ALTER TABLE ONLY public.application_trace_batches
    ADD CONSTRAINT application_trace_batches_pkey PRIMARY KEY (id);

CREATE TABLE public.application_trace_invocations (
    id uuid NOT NULL,
    run_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    parent_span_id character varying(16) NOT NULL,
    span_id character varying(16) NOT NULL,
    node_execution_id uuid,
    attempt integer NOT NULL,
    finalized boolean NOT NULL,
    created_at timestamp without time zone NOT NULL,
    finalized_at timestamp without time zone,
    agent_call_id uuid
);
ALTER TABLE ONLY public.application_trace_invocations
    ADD CONSTRAINT application_trace_invocations_pkey PRIMARY KEY (id);

CREATE TABLE public.agent_debug_conversations (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    app_id uuid NOT NULL,
    account_id uuid NOT NULL,
    conversation_id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    draft_type character varying(32) DEFAULT 'debug_build'::character varying NOT NULL
);
ALTER TABLE ONLY public.agent_debug_conversations
    ADD CONSTRAINT agent_debug_conversation_agent_account_draft_type_unique UNIQUE (tenant_id, agent_id, account_id, draft_type);
ALTER TABLE ONLY public.agent_debug_conversations
    ADD CONSTRAINT agent_debug_conversation_pkey PRIMARY KEY (id);

CREATE TABLE public.tool_published_apps (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    app_id uuid NOT NULL,
    user_id uuid NOT NULL,
    description text NOT NULL,
    llm_description text NOT NULL,
    query_description text NOT NULL,
    query_name character varying(40) NOT NULL,
    tool_name character varying(40) NOT NULL,
    author character varying(40) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL
);
ALTER TABLE ONLY public.tool_published_apps
    ADD CONSTRAINT published_app_tool_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.tool_published_apps
    ADD CONSTRAINT unique_published_app_tool UNIQUE (app_id, user_id);

CREATE TABLE public.tool_model_invokes (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    user_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    provider character varying(255) NOT NULL,
    tool_type character varying(40) NOT NULL,
    tool_name character varying(128) NOT NULL,
    model_parameters text NOT NULL,
    prompt_messages text NOT NULL,
    model_response text NOT NULL,
    prompt_tokens integer DEFAULT 0 NOT NULL,
    answer_tokens integer DEFAULT 0 NOT NULL,
    answer_unit_price numeric(10,4) NOT NULL,
    answer_price_unit numeric(10,7) DEFAULT 0.001 NOT NULL,
    provider_response_latency double precision DEFAULT 0 NOT NULL,
    total_price numeric(10,7),
    currency character varying(255) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL
);
ALTER TABLE ONLY public.tool_model_invokes
    ADD CONSTRAINT tool_model_invoke_pkey PRIMARY KEY (id);

CREATE TABLE public.trigger_oauth_tenant_clients (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    plugin_id character varying(255) NOT NULL,
    provider character varying(255) NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    encrypted_oauth_params text NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.trigger_oauth_tenant_clients
    ADD CONSTRAINT trigger_oauth_tenant_client_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.trigger_oauth_tenant_clients
    ADD CONSTRAINT unique_trigger_oauth_tenant_client UNIQUE (tenant_id, plugin_id, provider);

CREATE TABLE public.trigger_oauth_system_clients (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    plugin_id character varying(255) NOT NULL,
    provider character varying(255) NOT NULL,
    encrypted_oauth_params text NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.trigger_oauth_system_clients
    ADD CONSTRAINT trigger_oauth_system_client_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.trigger_oauth_system_clients
    ADD CONSTRAINT trigger_oauth_system_client_plugin_id_provider_idx UNIQUE (plugin_id, provider);

CREATE TABLE public.end_user_connections (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    account_id uuid,
    end_user_id uuid,
    provider character varying(255) NOT NULL,
    credential_type character varying(20) NOT NULL,
    name character varying(100) NOT NULL,
    encrypted_credentials text NOT NULL,
    status character varying(20) NOT NULL,
    oauth_client_source character varying(20),
    oauth_client_configuration_id uuid,
    oauth_client_id text,
    oauth_client_fingerprint character varying(64),
    oauth_plugin_unique_identifier character varying(512),
    expires_at timestamp without time zone,
    account_label text,
    revision integer DEFAULT 1 NOT NULL,
    last_active_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT end_user_connection_account_label_check CHECK ((((credential_type)::text = 'oauth2'::text) OR (account_label IS NULL))),
    CONSTRAINT end_user_connection_credential_type_check CHECK (((credential_type)::text = ANY ((ARRAY['api-key'::character varying, 'oauth2'::character varying])::text[]))),
    CONSTRAINT end_user_connection_name_check CHECK (((char_length((name)::text) >= 1) AND (char_length((name)::text) <= 100))),
    CONSTRAINT end_user_connection_oauth_check CHECK (((((credential_type)::text = 'api-key'::text) AND (oauth_client_source IS NULL) AND (oauth_client_configuration_id IS NULL) AND (oauth_client_id IS NULL) AND (expires_at IS NULL)) OR (((credential_type)::text = 'oauth2'::text) AND (oauth_client_source IS NOT NULL) AND ((oauth_client_source)::text = ANY ((ARRAY['workspace'::character varying, 'platform'::character varying])::text[]))))),
    CONSTRAINT end_user_connection_owner_check CHECK ((((account_id IS NOT NULL) AND (end_user_id IS NULL)) OR ((account_id IS NULL) AND (end_user_id IS NOT NULL)))),
    CONSTRAINT end_user_connection_revision_check CHECK ((revision > 0)),
    CONSTRAINT end_user_connection_status_check CHECK (((status)::text = ANY ((ARRAY['connected'::character varying, 'reconnect_required'::character varying, 'invalid'::character varying])::text[])))
);
ALTER TABLE ONLY public.end_user_connections
    ADD CONSTRAINT end_user_connection_scope_key UNIQUE (id, tenant_id, provider);
ALTER TABLE ONLY public.end_user_connections
    ADD CONSTRAINT end_user_connections_pkey PRIMARY KEY (id);

CREATE TABLE public.knowledge_fs_lifecycle_outbox (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    control_space_id uuid NOT NULL,
    operation_id uuid NOT NULL,
    idempotency_key character varying(255) NOT NULL,
    operation character varying(32) NOT NULL,
    command_payload json NOT NULL,
    expected_control_space_version bigint NOT NULL,
    expected_knowledge_space_revision bigint,
    command_schema_version integer DEFAULT 1 NOT NULL,
    status character varying(32) DEFAULT 'pending'::character varying NOT NULL,
    attempt_count integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp without time zone,
    last_attempt_at timestamp without time zone,
    lease_owner character varying(255),
    lease_expires_at timestamp without time zone,
    last_error_code character varying(255),
    last_error_message text,
    completed_at timestamp without time zone,
    retain_until timestamp without time zone,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT knowledge_fs_lifecycle_outbox_kfs_lifecycle_outbox_atte_3525 CHECK ((attempt_count >= 0)),
    CONSTRAINT knowledge_fs_lifecycle_outbox_kfs_lifecycle_outbox_expe_fcc8 CHECK ((expected_control_space_version >= 0)),
    CONSTRAINT knowledge_fs_lifecycle_outbox_kfs_lifecycle_outbox_leas_0471 CHECK (((((status)::text = 'processing'::text) AND (lease_owner IS NOT NULL) AND (lease_expires_at IS NOT NULL)) OR (((status)::text <> 'processing'::text) AND (lease_owner IS NULL) AND (lease_expires_at IS NULL)))),
    CONSTRAINT knowledge_fs_lifecycle_outbox_kfs_lifecycle_outbox_sche_518f CHECK ((command_schema_version >= 1)),
    CONSTRAINT knowledge_fs_lifecycle_outbox_kfs_lifecycle_outbox_stat_f761 CHECK (((status)::text = ANY ((ARRAY['pending'::character varying, 'processing'::character varying, 'succeeded'::character varying, 'retry'::character varying, 'dead_letter'::character varying])::text[]))),
    CONSTRAINT knowledge_fs_lifecycle_outbox_kfs_lifecycle_outbox_term_9f65 CHECK (((((status)::text = ANY ((ARRAY['succeeded'::character varying, 'dead_letter'::character varying])::text[])) AND (completed_at IS NOT NULL)) OR (((status)::text <> ALL ((ARRAY['succeeded'::character varying, 'dead_letter'::character varying])::text[])) AND (completed_at IS NULL))))
);
ALTER TABLE ONLY public.knowledge_fs_lifecycle_outbox
    ADD CONSTRAINT kfs_lifecycle_outbox_idempotency_uq UNIQUE (tenant_id, idempotency_key);
ALTER TABLE ONLY public.knowledge_fs_lifecycle_outbox
    ADD CONSTRAINT kfs_lifecycle_outbox_operation_uq UNIQUE (tenant_id, operation_id);
ALTER TABLE ONLY public.knowledge_fs_lifecycle_outbox
    ADD CONSTRAINT kfs_lifecycle_outbox_pkey PRIMARY KEY (id);

CREATE TABLE public.skill_draft_files (
    id uuid NOT NULL,
    skill_id uuid NOT NULL,
    path character varying(512) NOT NULL,
    kind character varying(32) NOT NULL,
    storage character varying(32),
    mime_type character varying(255),
    content_text text,
    tool_file_id uuid,
    size bigint,
    hash character varying(255),
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.skill_draft_files
    ADD CONSTRAINT skill_draft_file_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.skill_draft_files
    ADD CONSTRAINT skill_draft_file_skill_path_unique UNIQUE (skill_id, path);

CREATE TABLE public.skill_versions (
    id uuid NOT NULL,
    skill_id uuid NOT NULL,
    version_number integer NOT NULL,
    version_name character varying(128) DEFAULT ''::character varying NOT NULL,
    publish_note character varying(1024) DEFAULT ''::character varying NOT NULL,
    manifest text NOT NULL,
    archive_tool_file_id uuid NOT NULL,
    hash_code character varying(255) NOT NULL,
    archive_size bigint NOT NULL,
    published_by uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.skill_versions
    ADD CONSTRAINT skill_version_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.skill_versions
    ADD CONSTRAINT skill_version_skill_number_unique UNIQUE (skill_id, version_number);

CREATE TABLE public.composer_draft_revisions (
    tenant_id uuid NOT NULL,
    scope character varying(48) NOT NULL,
    revision uuid NOT NULL,
    managed boolean NOT NULL
);
ALTER TABLE ONLY public.composer_draft_revisions
    ADD CONSTRAINT composer_draft_revisions_pkey PRIMARY KEY (tenant_id, scope);

CREATE TABLE public.composer_candidate_operations (
    tenant_id uuid NOT NULL,
    scope character varying(48) NOT NULL,
    account_id uuid NOT NULL,
    operation_digest character varying(64) NOT NULL,
    candidate_agent_id uuid NOT NULL,
    candidate_kind character varying(32) NOT NULL,
    expected_revision character varying(36) NOT NULL,
    result_revision uuid NOT NULL,
    applied boolean NOT NULL,
    created_at timestamp without time zone NOT NULL
);
ALTER TABLE ONLY public.composer_candidate_operations
    ADD CONSTRAINT composer_candidate_operations_pkey PRIMARY KEY (tenant_id, scope, account_id, operation_digest);

CREATE TABLE public.agent_sandbox_usage_events (
    id uuid NOT NULL,
    provider character varying(32) NOT NULL,
    provider_project_id character varying(128) NOT NULL,
    allocation_id uuid,
    tenant_id uuid,
    app_id uuid,
    agent_id uuid,
    binding_id uuid,
    workspace_id uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    source character varying(32) NOT NULL,
    source_event_id character varying(255) NOT NULL,
    event_type character varying(96) NOT NULL,
    sandbox_id character varying(128),
    provider_execution_id character varying(128),
    operation_id uuid,
    lease_id uuid,
    attempt integer,
    purpose character varying(32),
    correlation json NOT NULL,
    occurred_at timestamp without time zone,
    received_at timestamp without time zone NOT NULL,
    payload json NOT NULL,
    canonical_hash character varying(64) NOT NULL,
    payload_versions json NOT NULL,
    resolution json NOT NULL,
    projection_status character varying(32) NOT NULL,
    projection_error_code character varying(96),
    processed_at timestamp without time zone,
    CONSTRAINT agent_sandbox_usage_events_sandbox_usage_event_source_c_80e2 CHECK (((source)::text = ANY ((ARRAY['application'::character varying, 'provider'::character varying])::text[])))
);
ALTER TABLE ONLY public.agent_sandbox_usage_events
    ADD CONSTRAINT agent_sandbox_usage_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.agent_sandbox_usage_events
    ADD CONSTRAINT sandbox_usage_event_unique UNIQUE (provider, provider_project_id, source, source_event_id);

CREATE TABLE public.agent_sandbox_executions (
    id uuid NOT NULL,
    provider character varying(32) NOT NULL,
    provider_project_id character varying(128) NOT NULL,
    allocation_id uuid,
    tenant_id uuid,
    app_id uuid,
    agent_id uuid,
    binding_id uuid,
    workspace_id uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    sandbox_id character varying(128) NOT NULL,
    provider_execution_id character varying(128) NOT NULL,
    attribution_status character varying(32) NOT NULL,
    template_id character varying(128),
    template_build_id character varying(128),
    vcpu_count integer,
    memory_mib bigint,
    started_at timestamp without time zone,
    started_at_source character varying(32),
    started_at_precision_ms integer,
    terminal_event_at timestamp without time zone,
    metered_duration_ms bigint,
    measurement_source character varying(32) NOT NULL,
    state character varying(16) NOT NULL,
    quality character varying(16) NOT NULL,
    close_reason character varying(64),
    terminal_event_id uuid,
    last_reconciled_at timestamp without time zone,
    revision integer NOT NULL,
    CONSTRAINT agent_sandbox_executions_sandbox_duration_check_check CHECK (((metered_duration_ms IS NULL) OR (metered_duration_ms >= 0))),
    CONSTRAINT agent_sandbox_executions_sandbox_memory_check_check CHECK (((memory_mib IS NULL) OR (memory_mib > 0))),
    CONSTRAINT agent_sandbox_executions_sandbox_metered_check_check CHECK ((((quality)::text <> 'metered'::text) OR (((state)::text = 'closed'::text) AND ((measurement_source)::text = 'provider_execution'::text) AND (metered_duration_ms IS NOT NULL) AND (started_at IS NOT NULL) AND (vcpu_count IS NOT NULL) AND (memory_mib IS NOT NULL)))),
    CONSTRAINT agent_sandbox_executions_sandbox_vcpu_check_check CHECK (((vcpu_count IS NULL) OR (vcpu_count > 0)))
);
ALTER TABLE ONLY public.agent_sandbox_executions
    ADD CONSTRAINT agent_sandbox_executions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.agent_sandbox_executions
    ADD CONSTRAINT sandbox_execution_unique UNIQUE (provider, provider_project_id, provider_execution_id);

CREATE TABLE public.account_step_by_step_tour_states (
    id uuid NOT NULL,
    account_id uuid NOT NULL,
    first_workspace_id uuid,
    skipped boolean DEFAULT false NOT NULL,
    completed_task_ids jsonb NOT NULL,
    manually_enabled_workspace_ids jsonb NOT NULL,
    manually_disabled_workspace_ids jsonb NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.account_step_by_step_tour_states
    ADD CONSTRAINT account_step_by_step_tour_state_account_id_key UNIQUE (account_id);
ALTER TABLE ONLY public.account_step_by_step_tour_states
    ADD CONSTRAINT account_step_by_step_tour_state_pkey PRIMARY KEY (id);

CREATE TABLE public.exporle_banners (
    id uuid NOT NULL,
    content json NOT NULL,
    link character varying(255) NOT NULL,
    sort integer NOT NULL,
    status character varying(255) DEFAULT 'enabled'::character varying NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    language character varying(255) DEFAULT 'en-US'::character varying NOT NULL
);
ALTER TABLE ONLY public.exporle_banners
    ADD CONSTRAINT exporler_banner_pkey PRIMARY KEY (id);

CREATE TABLE public.oauth_provider_apps (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    app_icon character varying(255) NOT NULL,
    app_label json DEFAULT '{}'::json NOT NULL,
    client_id character varying(255) NOT NULL,
    client_secret character varying(255) NOT NULL,
    redirect_uris json DEFAULT '[]'::json NOT NULL,
    scope character varying(255) DEFAULT 'read:name read:email read:avatar read:interface_language read:timezone'::character varying NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    auto_authorize boolean DEFAULT false NOT NULL
);
ALTER TABLE ONLY public.oauth_provider_apps
    ADD CONSTRAINT oauth_provider_app_pkey PRIMARY KEY (id);

CREATE TABLE public.workflow_run_archive_bundles (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    year integer NOT NULL,
    month integer NOT NULL,
    shard character varying(32) NOT NULL,
    bundle_id character varying(64) NOT NULL,
    workflow_run_count integer NOT NULL,
    row_count bigint NOT NULL,
    archive_bytes bigint NOT NULL,
    archived_at timestamp without time zone NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deletion_status character varying(16)
);
ALTER TABLE ONLY public.workflow_run_archive_bundles
    ADD CONSTRAINT workflow_run_archive_bundle_identity_uq UNIQUE (tenant_id, year, month, shard, bundle_id);
ALTER TABLE ONLY public.workflow_run_archive_bundles
    ADD CONSTRAINT workflow_run_archive_bundle_pkey PRIMARY KEY (id);

CREATE TABLE public.end_user_connection_revision_acceptances (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    end_user_id uuid NOT NULL,
    revision_id uuid NOT NULL,
    reason character varying(20) NOT NULL,
    source_revision_id uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT end_user_revision_acceptance_reason_check CHECK (((((reason)::text = 'approved'::text) AND (source_revision_id IS NULL)) OR (((reason)::text = 'inherited'::text) AND (source_revision_id IS NOT NULL) AND (source_revision_id <> revision_id))))
);
ALTER TABLE ONLY public.end_user_connection_revision_acceptances
    ADD CONSTRAINT end_user_connection_revision_acceptances_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.end_user_connection_revision_acceptances
    ADD CONSTRAINT end_user_revision_acceptance_end_user_key UNIQUE (tenant_id, app_id, end_user_id, revision_id);

CREATE TABLE public.oauth_clients (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    client_id text NOT NULL,
    client_id_hash character varying(64) NOT NULL,
    kind character varying(16) NOT NULL,
    name character varying(255) NOT NULL,
    redirect_uris jsonb NOT NULL,
    metadata_fetched_at timestamp with time zone,
    last_used_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT oauth_clients_oauth_client_kind_ck_check CHECK (((kind)::text = ANY ((ARRAY['cimd'::character varying, 'dcr'::character varying])::text[])))
);
ALTER TABLE ONLY public.oauth_clients
    ADD CONSTRAINT oauth_client_id_hash_uq UNIQUE (client_id_hash);
ALTER TABLE ONLY public.oauth_clients
    ADD CONSTRAINT oauth_client_pkey PRIMARY KEY (id);

CREATE TABLE public.knowledge_agent_workspace_settings (
    tenant_id uuid NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    updated_by_account_id uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);
ALTER TABLE ONLY public.knowledge_agent_workspace_settings
    ADD CONSTRAINT knowledge_agent_workspace_setting_pkey PRIMARY KEY (tenant_id);

CREATE TABLE public.knowledge_agent_grant_spaces (
    grant_id uuid NOT NULL,
    control_space_id uuid NOT NULL,
    tenant_id uuid NOT NULL
);
ALTER TABLE ONLY public.knowledge_agent_grant_spaces
    ADD CONSTRAINT knowledge_agent_grant_space_pkey PRIMARY KEY (grant_id, control_space_id);

CREATE TABLE public.knowledge_fs_staged_uploads (
    tenant_id uuid NOT NULL,
    account_id uuid NOT NULL,
    upload_file_id uuid NOT NULL,
    file_name character varying(512) NOT NULL,
    content_type character varying(255) NOT NULL,
    size_bytes bigint NOT NULL,
    checksum_sha256_base64 character varying(255) NOT NULL,
    expires_at timestamp without time zone NOT NULL,
    status character varying(16) DEFAULT 'uploaded'::character varying NOT NULL,
    control_space_id uuid,
    knowledge_space_id uuid,
    upload_session_id uuid,
    document_asset_id uuid,
    compilation_job_id uuid,
    claimed_at timestamp without time zone,
    last_error_code character varying(128),
    row_version bigint DEFAULT 0 NOT NULL,
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT knowledge_fs_staged_uploads_kfs_staged_upload_claimed_f_5070 CHECK (((((status)::text = 'claimed'::text) AND (control_space_id IS NOT NULL) AND (knowledge_space_id IS NOT NULL) AND (upload_session_id IS NOT NULL) AND (document_asset_id IS NOT NULL) AND (compilation_job_id IS NOT NULL) AND (claimed_at IS NOT NULL)) OR (((status)::text <> 'claimed'::text) AND (claimed_at IS NULL)))),
    CONSTRAINT knowledge_fs_staged_uploads_kfs_staged_upload_session_s_7525 CHECK ((((upload_session_id IS NULL) AND (knowledge_space_id IS NULL)) OR ((upload_session_id IS NOT NULL) AND (knowledge_space_id IS NOT NULL) AND (control_space_id IS NOT NULL)))),
    CONSTRAINT knowledge_fs_staged_uploads_kfs_staged_upload_size_ck_check CHECK ((size_bytes > 0)),
    CONSTRAINT knowledge_fs_staged_uploads_kfs_staged_upload_status_ck_check CHECK (((status)::text = ANY ((ARRAY['uploaded'::character varying, 'claiming'::character varying, 'claimed'::character varying, 'failed'::character varying, 'aborted'::character varying, 'expired'::character varying])::text[]))),
    CONSTRAINT knowledge_fs_staged_uploads_kfs_staged_upload_version_ck_check CHECK ((row_version >= 0))
);
ALTER TABLE ONLY public.knowledge_fs_staged_uploads
    ADD CONSTRAINT kfs_staged_upload_file_uq UNIQUE (upload_file_id);
ALTER TABLE ONLY public.knowledge_fs_staged_uploads
    ADD CONSTRAINT kfs_staged_upload_pkey PRIMARY KEY (id);

CREATE TABLE public.knowledge_fs_upgrade_sources (
    job_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    source_key character varying(255) NOT NULL,
    payload_snapshot json NOT NULL,
    status character varying(16) DEFAULT 'pending'::character varying NOT NULL,
    new_connection_id uuid,
    new_source_id uuid,
    initial_sync_task_id uuid,
    last_error_code character varying(128),
    last_error_message text,
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.knowledge_fs_upgrade_sources
    ADD CONSTRAINT kfs_upgrade_source_identity_uq UNIQUE (job_id, source_key);
ALTER TABLE ONLY public.knowledge_fs_upgrade_sources
    ADD CONSTRAINT kfs_upgrade_source_pkey PRIMARY KEY (id);

CREATE TABLE public.workflow_archive_logs (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    log_id uuid,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    workflow_id uuid NOT NULL,
    workflow_run_id uuid NOT NULL,
    created_by_role character varying(255) NOT NULL,
    created_by uuid NOT NULL,
    log_created_at timestamp without time zone,
    log_created_from character varying(255),
    run_version character varying(255) NOT NULL,
    run_status character varying(255) NOT NULL,
    run_triggered_from character varying(255) NOT NULL,
    run_error text,
    run_elapsed_time double precision DEFAULT 0 NOT NULL,
    run_total_tokens bigint DEFAULT 0 NOT NULL,
    run_total_steps integer DEFAULT 0,
    run_created_at timestamp without time zone NOT NULL,
    run_finished_at timestamp without time zone,
    run_exceptions_count integer DEFAULT 0,
    trigger_metadata text,
    archived_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.workflow_archive_logs
    ADD CONSTRAINT workflow_archive_log_pkey PRIMARY KEY (id);

CREATE TABLE public.provider_orders (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    provider_name character varying(255) NOT NULL,
    account_id uuid NOT NULL,
    payment_product_id character varying(191) NOT NULL,
    payment_id character varying(191),
    transaction_id character varying(191),
    quantity integer DEFAULT 1 NOT NULL,
    currency character varying(40),
    total_amount integer,
    payment_status character varying(40) DEFAULT 'wait_pay'::character varying NOT NULL,
    paid_at timestamp without time zone,
    pay_failed_at timestamp without time zone,
    refunded_at timestamp without time zone,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL
);
ALTER TABLE ONLY public.provider_orders
    ADD CONSTRAINT provider_order_pkey PRIMARY KEY (id);

CREATE TABLE public.knowledge_fs_api_credentials (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    control_space_id uuid NOT NULL,
    credential_hash character varying(255) NOT NULL,
    credential_prefix character varying(32) NOT NULL,
    credential_last4 character varying(4) NOT NULL,
    principal character varying(255) NOT NULL,
    allowed_actions json NOT NULL,
    status character varying(32) DEFAULT 'active'::character varying NOT NULL,
    revision bigint DEFAULT 0 NOT NULL,
    expires_at timestamp without time zone,
    last_used_at timestamp without time zone,
    created_by_account_id uuid,
    revoked_at timestamp without time zone,
    revoked_by_account_id uuid,
    revoke_reason character varying(255),
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT knowledge_fs_api_credentials_kfs_api_credential_revisio_684b CHECK ((revision >= 0))
);
ALTER TABLE ONLY public.knowledge_fs_api_credentials
    ADD CONSTRAINT kfs_api_credential_hash_uq UNIQUE (credential_hash);
ALTER TABLE ONLY public.knowledge_fs_api_credentials
    ADD CONSTRAINT kfs_api_credential_pkey PRIMARY KEY (id);

CREATE TABLE public.knowledge_fs_shadow_authorization_observations (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    ledger_id uuid NOT NULL,
    diff_key character varying(255) NOT NULL,
    producer character varying(255) NOT NULL,
    control_space_id uuid,
    principal character varying(255) NOT NULL,
    legacy_allowed boolean,
    dify_allowed boolean NOT NULL,
    decision character varying(32) NOT NULL,
    reason text NOT NULL,
    observed_revision json NOT NULL,
    observed_at timestamp without time zone NOT NULL,
    evidence_digest character varying(71) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);

CREATE TABLE public.knowledge_fs_cleanup_authorizations (
    id uuid DEFAULT public.uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    ledger_id uuid NOT NULL,
    request_id uuid NOT NULL,
    plan_schema_version character varying(32) NOT NULL,
    plan_digest character varying(71) NOT NULL,
    targets json NOT NULL,
    readiness_evidence json NOT NULL,
    requested_by_account_id uuid NOT NULL,
    requested_at timestamp without time zone NOT NULL,
    readiness_ledger_cas_version bigint NOT NULL,
    status character varying(16) DEFAULT 'requested'::character varying NOT NULL,
    approved_by_account_id uuid,
    approved_at timestamp without time zone,
    approval_expires_at timestamp without time zone,
    approved_ledger_cas_version bigint,
    started_by_account_id uuid,
    started_at timestamp without time zone,
    started_ledger_cas_version bigint,
    row_version bigint DEFAULT 0 NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    completed_by_account_id uuid,
    completed_at timestamp without time zone,
    completion_evidence json,
    completed_ledger_cas_version bigint,
    CONSTRAINT knowledge_fs_cleanup_authorizations_kfs_cleanup_authori_0e9e CHECK ((row_version >= 0)),
    CONSTRAINT knowledge_fs_cleanup_authorizations_kfs_cleanup_authori_262c CHECK (((readiness_ledger_cas_version >= 0) AND ((approved_ledger_cas_version IS NULL) OR (approved_ledger_cas_version >= 0)) AND ((started_ledger_cas_version IS NULL) OR (started_ledger_cas_version >= 0)) AND ((completed_ledger_cas_version IS NULL) OR (completed_ledger_cas_version >= 0)))),
    CONSTRAINT knowledge_fs_cleanup_authorizations_kfs_cleanup_authori_6b29 CHECK (((((status)::text = 'requested'::text) AND (approved_by_account_id IS NULL) AND (approved_at IS NULL) AND (approval_expires_at IS NULL) AND (approved_ledger_cas_version IS NULL) AND (started_by_account_id IS NULL) AND (started_at IS NULL) AND (started_ledger_cas_version IS NULL) AND (completed_by_account_id IS NULL) AND (completed_at IS NULL) AND (completion_evidence IS NULL) AND (completed_ledger_cas_version IS NULL)) OR (((status)::text = 'approved'::text) AND (approved_by_account_id IS NOT NULL) AND (approved_at IS NOT NULL) AND (approval_expires_at IS NOT NULL) AND (approved_ledger_cas_version IS NOT NULL) AND (started_by_account_id IS NULL) AND (started_at IS NULL) AND (started_ledger_cas_version IS NULL) AND (completed_by_account_id IS NULL) AND (completed_at IS NULL) AND (completion_evidence IS NULL) AND (completed_ledger_cas_version IS NULL)) OR (((status)::text = 'started'::text) AND (approved_by_account_id IS NOT NULL) AND (approved_at IS NOT NULL) AND (approval_expires_at IS NOT NULL) AND (approved_ledger_cas_version IS NOT NULL) AND (started_by_account_id IS NOT NULL) AND (started_at IS NOT NULL) AND (started_ledger_cas_version IS NOT NULL) AND (completed_by_account_id IS NULL) AND (completed_at IS NULL) AND (completion_evidence IS NULL) AND (completed_ledger_cas_version IS NULL)) OR (((status)::text = 'completed'::text) AND (approved_by_account_id IS NOT NULL) AND (approved_at IS NOT NULL) AND (approval_expires_at IS NOT NULL) AND (approved_ledger_cas_version IS NOT NULL) AND (started_by_account_id IS NOT NULL) AND (started_at IS NOT NULL) AND (started_ledger_cas_version IS NOT NULL) AND (completed_by_account_id IS NOT NULL) AND (completed_at IS NOT NULL) AND (completion_evidence IS NOT NULL) AND (completed_ledger_cas_version IS NOT NULL)))),
    CONSTRAINT knowledge_fs_cleanup_authorizations_kfs_cleanup_authori_92b7 CHECK (((completed_at IS NULL) OR (completed_at >= started_at))),
    CONSTRAINT knowledge_fs_cleanup_authorizations_kfs_cleanup_authori_edbd CHECK (((approval_expires_at IS NULL) OR (approval_expires_at > approved_at)))
);
ALTER TABLE ONLY public.knowledge_fs_cleanup_authorizations
    ADD CONSTRAINT kfs_cleanup_authorization_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.knowledge_fs_cleanup_authorizations
    ADD CONSTRAINT kfs_cleanup_authorization_request_uq UNIQUE (tenant_id, ledger_id, request_id);
