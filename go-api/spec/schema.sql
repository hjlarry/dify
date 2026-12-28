-- PostgreSQL schema subset for sqlc and disposable tests. Never apply to an existing database.
-- Base: 2026-12-28 core schema extract. Generated columns follow the Python migrations.
-- Supplement below: Dify 1.21.1 (59bbccaa06b2), api/migrations/versions and api/models.
-- Requires uuid-ossp and uuidv7() (PostgreSQL 18+ or Dify migration 1c9ba48be8e4).

CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

CREATE TABLE public.tenants (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    name character varying(255) NOT NULL,
    encrypt_public_key text,
    "status" character varying(255) DEFAULT 'normal'::character varying NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    plan character varying(255) DEFAULT 'basic'::character varying NOT NULL,
    custom_config text,
    CONSTRAINT tenant_pkey PRIMARY KEY (id)
);

CREATE TABLE public.accounts (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    name character varying(255) NOT NULL,
    email character varying(255) NOT NULL,
    password character varying(255),
    password_salt character varying(255),
    avatar character varying(255),
    interface_language character varying(255),
    interface_theme character varying(255),
    timezone character varying(255),
    last_login_at timestamp without time zone,
    last_login_ip character varying(255),
    "status" character varying(16) DEFAULT 'active'::character varying NOT NULL,
    initialized_at timestamp without time zone,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    last_active_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    normalized_email character varying(255),
    first_workspace_created_at timestamp without time zone,
    be_end_user_at timestamp without time zone,
    CONSTRAINT account_pkey PRIMARY KEY (id)
);
CREATE INDEX account_email_idx ON public.accounts USING btree (email);
CREATE INDEX account_normalized_email_idx ON public.accounts USING btree (normalized_email);
CREATE UNIQUE INDEX account_normalized_email_recent_unique_idx ON public.accounts USING btree (normalized_email) WHERE (created_at >= '2026-09-18 02:33:08.563563'::timestamp without time zone);

CREATE TABLE public.tenant_account_joins (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    account_id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    "role" character varying(16) DEFAULT 'normal'::character varying NOT NULL,
    invited_by uuid,
    current boolean DEFAULT false NOT NULL,
    last_opened_at timestamp without time zone,
    CONSTRAINT tenant_account_join_pkey PRIMARY KEY (id),
    CONSTRAINT unique_tenant_account_join UNIQUE (tenant_id, account_id)
);
CREATE INDEX tenant_account_join_account_id_idx ON public.tenant_account_joins USING btree (account_id);
CREATE INDEX tenant_account_join_tenant_id_idx ON public.tenant_account_joins USING btree (tenant_id);

CREATE TABLE public.account_integrates (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    account_id uuid NOT NULL,
    provider character varying(16) NOT NULL,
    open_id character varying(255) NOT NULL,
    encrypted_token character varying(255) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    CONSTRAINT account_integrate_pkey PRIMARY KEY (id),
    CONSTRAINT unique_account_provider UNIQUE (account_id, provider),
    CONSTRAINT unique_provider_open_id UNIQUE (provider, open_id)
);

CREATE TABLE public.api_tokens (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    app_id uuid,
    "type" character varying(16) NOT NULL,
    token character varying(255) NOT NULL,
    last_used_at timestamp without time zone,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    tenant_id uuid,
    CONSTRAINT api_token_pkey PRIMARY KEY (id)
);
CREATE INDEX api_token_app_id_type_idx ON public.api_tokens USING btree (app_id, type);
CREATE INDEX api_token_tenant_idx ON public.api_tokens USING btree (tenant_id, type);
CREATE INDEX api_token_token_idx ON public.api_tokens USING btree (token, type);

CREATE TABLE public.apps (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    name character varying(255) NOT NULL,
    "mode" character varying(255) NOT NULL,
    icon character varying(255),
    icon_background character varying(255),
    app_model_config_id uuid,
    "status" character varying(255) DEFAULT 'normal'::character varying NOT NULL,
    enable_site boolean NOT NULL,
    enable_api boolean NOT NULL,
    api_rpm integer DEFAULT 0 NOT NULL,
    api_rph integer DEFAULT 0 NOT NULL,
    is_demo boolean DEFAULT false NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    is_public boolean DEFAULT false NOT NULL,
    is_universal boolean DEFAULT false NOT NULL,
    workflow_id uuid,
    description text DEFAULT ''::character varying NOT NULL,
    tracing text,
    max_active_requests integer,
    icon_type character varying(255),
    created_by uuid,
    updated_by uuid,
    use_icon_as_answer_icon boolean DEFAULT false NOT NULL,
    maintainer uuid,
    CONSTRAINT app_pkey PRIMARY KEY (id)
);
CREATE INDEX app_tenant_id_idx ON public.apps USING btree (tenant_id);
CREATE INDEX app_tenant_maintainer_idx ON public.apps USING btree (tenant_id, maintainer);

CREATE TABLE public.app_model_configs (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    app_id uuid NOT NULL,
    provider character varying(255),
    model_id character varying(255),
    configs json,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    opening_statement text,
    suggested_questions text,
    model text,
    user_input_form text,
    pre_prompt text,
    agent_mode text,
    suggested_questions_after_answer text,
    more_like_this text,
    speech_to_text text,
    sensitive_word_avoidance text,
    retriever_resource text,
    dataset_query_variable character varying(255),
    prompt_type character varying(255) DEFAULT 'simple'::character varying NOT NULL,
    chat_prompt_config text,
    completion_prompt_config text,
    dataset_configs text,
    external_data_tools text,
    file_upload text,
    text_to_speech text,
    created_by uuid,
    updated_by uuid,
    CONSTRAINT app_model_config_pkey PRIMARY KEY (id)
);
CREATE INDEX app_app_id_idx ON public.app_model_configs USING btree (app_id);

CREATE TABLE public.sites (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    app_id uuid NOT NULL,
    title character varying(255) NOT NULL,
    icon character varying(255),
    icon_background character varying(255),
    description text,
    default_language character varying(255) NOT NULL,
    copyright character varying(255),
    privacy_policy character varying(255),
    customize_domain character varying(255),
    customize_token_strategy character varying(255) NOT NULL,
    prompt_public boolean DEFAULT false NOT NULL,
    "status" character varying(255) DEFAULT 'normal'::character varying NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    code character varying(255),
    custom_disclaimer text NOT NULL,
    show_workflow_steps boolean DEFAULT true NOT NULL,
    chat_color_theme character varying(255),
    chat_color_theme_inverted boolean DEFAULT false NOT NULL,
    icon_type character varying(255),
    created_by uuid,
    updated_by uuid,
    use_icon_as_answer_icon boolean DEFAULT false NOT NULL,
    input_placeholder character varying(255),
    CONSTRAINT site_pkey PRIMARY KEY (id)
);
CREATE INDEX site_app_id_idx ON public.sites USING btree (app_id);
CREATE INDEX site_code_idx ON public.sites USING btree (code, status);

CREATE TABLE public.end_users (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid,
    "type" character varying(255) NOT NULL,
    name character varying(255),
    is_anonymous boolean DEFAULT true NOT NULL,
    session_id character varying(255) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    external_user_id character varying(255),
    account_id uuid,
    CONSTRAINT end_user_pkey PRIMARY KEY (id),
    CONSTRAINT end_user_app_account_key UNIQUE (tenant_id, app_id, type, account_id)
);
CREATE INDEX end_user_account_apps_idx ON public.end_users USING btree (account_id, type, tenant_id, app_id, id);
CREATE INDEX end_user_session_id_idx ON public.end_users USING btree (session_id, type);
CREATE INDEX end_user_tenant_session_id_idx ON public.end_users USING btree (tenant_id, session_id, type);
CREATE INDEX idx_end_users_legacy_type ON public.end_users USING btree (id) WHERE ((type)::text = 'service_api'::text);

CREATE TABLE public.app_mcp_servers (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    name character varying(255) NOT NULL,
    description character varying(255) NOT NULL,
    server_code character varying(255) NOT NULL,
    "status" character varying(255) DEFAULT 'normal'::character varying NOT NULL,
    parameters text NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT app_mcp_server_pkey PRIMARY KEY (id),
    CONSTRAINT unique_app_mcp_server_server_code UNIQUE (server_code),
    CONSTRAINT unique_app_mcp_server_tenant_app_id UNIQUE (tenant_id, app_id)
);

CREATE TABLE public.tags (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid,
    "type" character varying(16) NOT NULL,
    name character varying(255) NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    CONSTRAINT tag_pkey PRIMARY KEY (id)
);
CREATE INDEX tag_name_idx ON public.tags USING btree (name);
CREATE INDEX tag_type_idx ON public.tags USING btree (type);

CREATE TABLE public.tag_bindings (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid,
    tag_id uuid,
    target_id uuid,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    CONSTRAINT tag_binding_pkey PRIMARY KEY (id)
);
CREATE INDEX tag_bind_tag_id_idx ON public.tag_bindings USING btree (tag_id);
CREATE INDEX tag_bind_target_id_idx ON public.tag_bindings USING btree (target_id);

CREATE TABLE public.workflows (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    "type" character varying(255) NOT NULL,
    version character varying(255) NOT NULL,
    graph text NOT NULL,
    features text NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_by uuid,
    updated_at timestamp without time zone NOT NULL,
    environment_variables text DEFAULT '{}'::text NOT NULL,
    conversation_variables text DEFAULT '{}'::text NOT NULL,
    marked_name character varying DEFAULT ''::character varying NOT NULL,
    marked_comment character varying DEFAULT ''::character varying NOT NULL,
    rag_pipeline_variables text DEFAULT '{}'::text NOT NULL,
    kind character varying(255),
    version_number integer,
    CONSTRAINT workflow_pkey PRIMARY KEY (id)
);
CREATE INDEX workflow_app_created_idx ON public.workflows USING btree (app_id, created_at DESC);
CREATE UNIQUE INDEX workflow_app_version_number_idx ON public.workflows USING btree (app_id, version_number) WHERE (version_number IS NOT NULL);
CREATE INDEX workflow_created_at_id_idx ON public.workflows USING btree (created_at, id);
CREATE INDEX workflow_version_idx ON public.workflows USING btree (tenant_id, app_id, version);

CREATE TABLE public.workflow_runs (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    sequence_number integer,
    workflow_id uuid NOT NULL,
    "type" character varying(255) NOT NULL,
    triggered_from character varying(255) NOT NULL,
    version character varying(255) NOT NULL,
    graph text,
    inputs text,
    "status" character varying(255) NOT NULL,
    outputs text,
    error text,
    elapsed_time double precision DEFAULT 0 NOT NULL,
    total_tokens integer DEFAULT 0 NOT NULL,
    total_steps integer DEFAULT 0,
    created_by_role character varying(255) NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    finished_at timestamp without time zone,
    exceptions_count integer DEFAULT 0,
    task_id uuid,
    stop_requested_at timestamp without time zone,
    connection_context text,
    CONSTRAINT workflow_run_pkey PRIMARY KEY (id)
);
CREATE INDEX workflow_run_created_at_id_idx ON public.workflow_runs USING btree (created_at, id);
CREATE INDEX workflow_run_end_user_recent_idx ON public.workflow_runs USING btree (tenant_id, app_id, created_by_role, created_by, triggered_from, created_at);
CREATE INDEX workflow_run_task_id_idx ON public.workflow_runs USING btree (task_id) WHERE (task_id IS NOT NULL);
CREATE INDEX workflow_run_tenant_app_sequence_idx ON public.workflow_runs USING btree (tenant_id, app_id, sequence_number);
CREATE INDEX workflow_run_triggerd_from_idx ON public.workflow_runs USING btree (tenant_id, app_id, triggered_from);

CREATE TABLE public.workflow_node_executions (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    workflow_id uuid NOT NULL,
    triggered_from character varying(255) NOT NULL,
    workflow_run_id uuid,
    "index" integer NOT NULL,
    predecessor_node_id character varying(255),
    node_id character varying(255) NOT NULL,
    node_type character varying(255) NOT NULL,
    title character varying(255) NOT NULL,
    inputs text,
    process_data text,
    outputs text,
    "status" character varying(255) NOT NULL,
    error text,
    elapsed_time double precision DEFAULT 0 NOT NULL,
    execution_metadata text,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    created_by_role character varying(255) NOT NULL,
    created_by uuid NOT NULL,
    finished_at timestamp without time zone,
    node_execution_id character varying(255),
    agent_workspace_binding_id uuid,
    triggered_from_workflow_id uuid,
    triggered_from_node_execution_id character varying(255),
    CONSTRAINT workflow_node_execution_pkey PRIMARY KEY (id)
);
CREATE INDEX workflow_node_execution_created_at_idx ON public.workflow_node_executions USING btree (created_at);
CREATE INDEX workflow_node_execution_id_idx ON public.workflow_node_executions USING btree (tenant_id, app_id, workflow_id, triggered_from, node_execution_id);
CREATE INDEX workflow_node_execution_node_run_idx ON public.workflow_node_executions USING btree (tenant_id, app_id, workflow_id, triggered_from, node_id);
CREATE INDEX workflow_node_execution_node_type_idx ON public.workflow_node_executions USING btree (node_type);
CREATE INDEX workflow_node_execution_tenant_id_idx ON public.workflow_node_executions USING btree (tenant_id);
CREATE INDEX workflow_node_execution_workflow_run_id_idx ON public.workflow_node_executions USING btree (workflow_run_id);
CREATE INDEX workflow_node_execution_workflow_run_idx ON public.workflow_node_executions USING btree (tenant_id, app_id, workflow_id, triggered_from, workflow_run_id);
CREATE INDEX workflow_node_executions_tenant_id_idx ON public.workflow_node_executions USING btree (tenant_id, workflow_id, node_id, created_at DESC);

CREATE TABLE public.workflow_app_logs (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    workflow_id uuid NOT NULL,
    workflow_run_id uuid NOT NULL,
    created_from character varying(255) NOT NULL,
    created_by_role character varying(255) NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    CONSTRAINT workflow_app_log_pkey PRIMARY KEY (id)
);
CREATE INDEX workflow_app_log_app_created_at_idx ON public.workflow_app_logs USING btree (tenant_id, app_id, created_at DESC);
CREATE INDEX workflow_app_log_app_idx ON public.workflow_app_logs USING btree (tenant_id, app_id);
CREATE INDEX workflow_app_log_workflow_run_id_idx ON public.workflow_app_logs USING btree (workflow_run_id);

CREATE TABLE public.workflow_conversation_variables (
    id uuid NOT NULL,
    conversation_id uuid NOT NULL,
    app_id uuid NOT NULL,
    data text NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT workflow__conversation_variables_pkey PRIMARY KEY (id, conversation_id)
);
CREATE INDEX workflow_conversation_variables_app_id_idx ON public.workflow_conversation_variables USING btree (app_id);
CREATE INDEX workflow_conversation_variables_conversation_id_idx ON public.workflow_conversation_variables USING btree (conversation_id);
CREATE INDEX workflow_conversation_variables_created_at_idx ON public.workflow_conversation_variables USING btree (created_at);

CREATE TABLE public.tool_workflow_providers (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    name character varying(255) NOT NULL,
    icon character varying(255) NOT NULL,
    app_id uuid NOT NULL,
    user_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    description text NOT NULL,
    parameter_configuration text DEFAULT '[]'::text NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    privacy_policy character varying(255) DEFAULT ''::character varying,
    version character varying(255) DEFAULT ''::character varying NOT NULL,
    label character varying(255) DEFAULT ''::character varying NOT NULL,
    CONSTRAINT tool_workflow_provider_pkey PRIMARY KEY (id),
    CONSTRAINT unique_workflow_tool_provider UNIQUE (name, tenant_id),
    CONSTRAINT unique_workflow_tool_provider_app_id UNIQUE (tenant_id, app_id)
);

CREATE TABLE public.app_triggers (
    id uuid DEFAULT uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    node_id character varying(64) NOT NULL,
    trigger_type character varying(50) NOT NULL,
    title character varying(255) NOT NULL,
    provider_name character varying(255) DEFAULT ''::character varying,
    "status" character varying(50) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    CONSTRAINT app_trigger_pkey PRIMARY KEY (id)
);
CREATE INDEX app_trigger_tenant_app_idx ON public.app_triggers USING btree (tenant_id, app_id);

CREATE TABLE public.workflow_schedule_plans (
    id uuid DEFAULT uuidv7() NOT NULL,
    app_id uuid NOT NULL,
    node_id character varying(64) NOT NULL,
    tenant_id uuid NOT NULL,
    cron_expression character varying(255) NOT NULL,
    timezone character varying(64) NOT NULL,
    next_run_at timestamp without time zone,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT workflow_schedule_plan_pkey PRIMARY KEY (id),
    CONSTRAINT uniq_app_node UNIQUE (app_id, node_id)
);
CREATE INDEX workflow_schedule_plan_next_idx ON public.workflow_schedule_plans USING btree (next_run_at);

CREATE TABLE public.workflow_webhook_triggers (
    id uuid DEFAULT uuidv7() NOT NULL,
    app_id uuid NOT NULL,
    node_id character varying(64) NOT NULL,
    tenant_id uuid NOT NULL,
    webhook_id character varying(24) NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT workflow_webhook_trigger_pkey PRIMARY KEY (id),
    CONSTRAINT uniq_node UNIQUE (app_id, node_id),
    CONSTRAINT uniq_webhook_id UNIQUE (webhook_id)
);
CREATE INDEX workflow_webhook_trigger_tenant_idx ON public.workflow_webhook_triggers USING btree (tenant_id);

CREATE TABLE public.workflow_plugin_triggers (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    app_id uuid NOT NULL,
    node_id character varying(64) NOT NULL,
    tenant_id uuid NOT NULL,
    provider_id character varying(512) NOT NULL,
    event_name character varying(255) NOT NULL,
    subscription_id character varying(255) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT workflow_plugin_trigger_pkey PRIMARY KEY (id),
    CONSTRAINT uniq_app_node_subscription UNIQUE (app_id, node_id)
);
CREATE INDEX workflow_plugin_trigger_tenant_subscription_idx ON public.workflow_plugin_triggers USING btree (tenant_id, subscription_id, event_name);

CREATE TABLE public.workflow_trigger_logs (
    id uuid DEFAULT uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    workflow_id uuid NOT NULL,
    workflow_run_id uuid,
    root_node_id character varying(255),
    trigger_metadata text NOT NULL,
    trigger_type character varying(50) NOT NULL,
    trigger_data text NOT NULL,
    inputs text NOT NULL,
    outputs text,
    "status" character varying(50) NOT NULL,
    error text,
    queue_name character varying(100) NOT NULL,
    celery_task_id character varying(255),
    retry_count integer NOT NULL,
    elapsed_time double precision,
    total_tokens integer,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    created_by_role character varying(255) NOT NULL,
    created_by character varying(255) NOT NULL,
    triggered_at timestamp without time zone,
    finished_at timestamp without time zone,
    CONSTRAINT workflow_trigger_log_pkey PRIMARY KEY (id)
);
CREATE INDEX workflow_trigger_log_created_at_idx ON public.workflow_trigger_logs USING btree (created_at);
CREATE INDEX workflow_trigger_log_status_idx ON public.workflow_trigger_logs USING btree (status);
CREATE INDEX workflow_trigger_log_tenant_app_idx ON public.workflow_trigger_logs USING btree (tenant_id, app_id);
CREATE INDEX workflow_trigger_log_workflow_id_idx ON public.workflow_trigger_logs USING btree (workflow_id);
CREATE INDEX workflow_trigger_log_workflow_run_idx ON public.workflow_trigger_logs USING btree (workflow_run_id);

CREATE TABLE public.workflow_pauses (
    workflow_id uuid NOT NULL,
    workflow_run_id uuid NOT NULL,
    resumed_at timestamp without time zone,
    state_object_key character varying(255) NOT NULL,
    id uuid DEFAULT uuidv7() NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT workflow_pauses_pkey PRIMARY KEY (id),
    CONSTRAINT workflow_pauses_workflow_run_id_key UNIQUE (workflow_run_id)
);

CREATE TABLE public.workflow_pause_reasons (
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    pause_id uuid NOT NULL,
    type_ character varying(20) NOT NULL,
    form_id character varying(36) NOT NULL,
    node_id character varying(255) NOT NULL,
    message character varying(255) NOT NULL,
    CONSTRAINT workflow_pause_reasons_pkey PRIMARY KEY (id)
);
CREATE INDEX workflow_pause_reasons_pause_id_idx ON public.workflow_pause_reasons USING btree (pause_id);

CREATE TABLE public.human_input_forms (
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    workflow_run_id uuid,
    form_kind character varying(20) NOT NULL,
    node_id character varying(60) NOT NULL,
    form_definition text NOT NULL,
    rendered_content text NOT NULL,
    "status" character varying(20) NOT NULL,
    expiration_time timestamp without time zone NOT NULL,
    selected_action_id character varying(200),
    submitted_data text,
    submitted_at timestamp without time zone,
    submission_user_id uuid,
    submission_end_user_id uuid,
    completed_by_recipient_id uuid,
    conversation_id uuid,
    CONSTRAINT human_input_forms_pkey PRIMARY KEY (id)
);
CREATE INDEX human_input_forms_status_created_at_idx ON public.human_input_forms USING btree (status, created_at);
CREATE INDEX human_input_forms_status_expiration_time_idx ON public.human_input_forms USING btree (status, expiration_time);
CREATE INDEX human_input_forms_workflow_run_id_node_id_idx ON public.human_input_forms USING btree (workflow_run_id, node_id);

CREATE TABLE public.conversations (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    app_id uuid NOT NULL,
    app_model_config_id uuid,
    model_provider character varying(255),
    override_model_configs text,
    model_id character varying(255),
    "mode" character varying(255) NOT NULL,
    name character varying(255) NOT NULL,
    inputs json NOT NULL,
    introduction text,
    system_instruction text,
    system_instruction_tokens integer DEFAULT 0 NOT NULL,
    "status" character varying(255) NOT NULL,
    from_source character varying(255) NOT NULL,
    from_end_user_id uuid,
    from_account_id uuid,
    read_at timestamp without time zone,
    read_account_id uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    summary text,
    is_deleted boolean DEFAULT false NOT NULL,
    invoke_from character varying(255),
    dialogue_count integer DEFAULT 0 NOT NULL,
    agent_workspace_binding_id uuid,
    CONSTRAINT conversation_pkey PRIMARY KEY (id)
);
CREATE INDEX conversation_app_created_at_idx ON public.conversations USING btree (app_id, created_at DESC) WHERE (is_deleted IS FALSE);
CREATE INDEX conversation_app_from_user_idx ON public.conversations USING btree (app_id, from_source, from_end_user_id);
CREATE INDEX conversation_app_updated_at_idx ON public.conversations USING btree (app_id, updated_at DESC) WHERE (is_deleted IS FALSE);
CREATE INDEX conversation_is_deleted_updated_at_idx ON public.conversations USING btree (is_deleted, updated_at) WHERE (is_deleted IS TRUE);
CREATE INDEX conversations_app_id_idx ON public.conversations USING btree (app_id);
CREATE INDEX conversations_created_at_idx ON public.conversations USING btree (created_at);
CREATE INDEX conversations_updated_at_idx ON public.conversations USING btree (updated_at);

CREATE TABLE public.messages (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    app_id uuid NOT NULL,
    model_provider character varying(255),
    model_id character varying(255),
    override_model_configs text,
    conversation_id uuid NOT NULL,
    inputs json NOT NULL,
    query text NOT NULL,
    message json NOT NULL,
    message_tokens integer DEFAULT 0 NOT NULL,
    message_unit_price numeric(10,4) NOT NULL,
    answer text NOT NULL,
    answer_tokens integer DEFAULT 0 NOT NULL,
    answer_unit_price numeric(10,4) NOT NULL,
    provider_response_latency double precision DEFAULT 0 NOT NULL,
    total_price numeric(10,7),
    currency character varying(255) NOT NULL,
    from_source character varying(255) NOT NULL,
    from_end_user_id uuid,
    from_account_id uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    agent_based boolean DEFAULT false NOT NULL,
    message_price_unit numeric(10,7) DEFAULT 0.001 NOT NULL,
    answer_price_unit numeric(10,7) DEFAULT 0.001 NOT NULL,
    workflow_run_id uuid,
    "status" character varying(255) DEFAULT 'normal'::character varying NOT NULL,
    error text,
    message_metadata text,
    invoke_from character varying(255),
    parent_message_id uuid,
    app_mode character varying(255),
    CONSTRAINT message_pkey PRIMARY KEY (id)
);
CREATE INDEX message_account_idx ON public.messages USING btree (app_id, from_source, from_account_id);
CREATE INDEX message_app_id_idx ON public.messages USING btree (app_id, created_at);
CREATE INDEX message_app_mode_idx ON public.messages USING btree (app_mode);
CREATE INDEX message_app_workflow_run_idx ON public.messages USING btree (app_id, workflow_run_id, conversation_id);
CREATE INDEX message_conversation_id_idx ON public.messages USING btree (conversation_id);
CREATE INDEX message_created_at_id_idx ON public.messages USING btree (created_at, id);
CREATE INDEX message_end_user_idx ON public.messages USING btree (app_id, from_source, from_end_user_id);
CREATE INDEX message_workflow_run_id_idx ON public.messages USING btree (conversation_id, workflow_run_id);

CREATE TABLE public.message_files (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    message_id uuid NOT NULL,
    "type" character varying(255) NOT NULL,
    transfer_method character varying(255) NOT NULL,
    url text,
    upload_file_id uuid,
    created_by_role character varying(255) NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    belongs_to character varying(255),
    CONSTRAINT message_file_pkey PRIMARY KEY (id)
);
CREATE INDEX message_file_created_by_idx ON public.message_files USING btree (created_by);
CREATE INDEX message_file_message_idx ON public.message_files USING btree (message_id);
CREATE INDEX message_file_upload_file_id_idx ON public.message_files USING btree (upload_file_id);

CREATE TABLE public.message_feedbacks (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    app_id uuid NOT NULL,
    conversation_id uuid NOT NULL,
    message_id uuid NOT NULL,
    rating character varying(255) NOT NULL,
    content text,
    from_source character varying(255) NOT NULL,
    from_end_user_id uuid,
    from_account_id uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    CONSTRAINT message_feedback_pkey PRIMARY KEY (id)
);
CREATE INDEX message_feedback_app_idx ON public.message_feedbacks USING btree (app_id);
CREATE INDEX message_feedback_conversation_idx ON public.message_feedbacks USING btree (conversation_id, from_source, rating);
CREATE INDEX message_feedback_message_idx ON public.message_feedbacks USING btree (message_id, from_source);

CREATE TABLE public.upload_files (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    storage_type character varying(255) NOT NULL,
    "key" character varying(255) NOT NULL,
    name character varying(255) NOT NULL,
    size integer NOT NULL,
    extension character varying(255) NOT NULL,
    mime_type character varying(255),
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    used boolean DEFAULT false NOT NULL,
    used_by uuid,
    used_at timestamp without time zone,
    hash character varying(255),
    created_by_role character varying(255) DEFAULT 'account'::character varying NOT NULL,
    source_url text DEFAULT ''::character varying NOT NULL,
    CONSTRAINT upload_file_pkey PRIMARY KEY (id)
);
CREATE INDEX upload_file_owner_idx ON public.upload_files USING btree (tenant_id, created_by_role, created_by);

CREATE TABLE public.providers (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    provider_name character varying(255) NOT NULL,
    provider_type character varying(40) DEFAULT 'custom'::character varying NOT NULL,
    encrypted_config text,
    is_valid boolean DEFAULT false NOT NULL,
    last_used timestamp without time zone,
    quota_type character varying(40) DEFAULT ''::character varying,
    quota_limit bigint,
    quota_used bigint,
    credential_id uuid,
    CONSTRAINT provider_pkey PRIMARY KEY (id),
    CONSTRAINT unique_provider_name_type_quota UNIQUE (tenant_id, provider_name, provider_type, quota_type)
);
CREATE INDEX provider_tenant_id_provider_idx ON public.providers USING btree (tenant_id, provider_name);

CREATE TABLE public.provider_credentials (
    id uuid DEFAULT uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    provider_name character varying(255) NOT NULL,
    credential_name character varying(255) NOT NULL,
    encrypted_config text NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    user_id uuid,
    visibility character varying(40) DEFAULT 'all_team_members'::character varying NOT NULL,
    CONSTRAINT provider_credential_pkey PRIMARY KEY (id)
);
CREATE INDEX provider_credential_tenant_provider_idx ON public.provider_credentials USING btree (tenant_id, provider_name);

CREATE TABLE public.provider_models (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    provider_name character varying(255) NOT NULL,
    model_name character varying(255) NOT NULL,
    model_type character varying(40) NOT NULL,
    encrypted_config text,
    is_valid boolean DEFAULT false NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    credential_id uuid,
    CONSTRAINT provider_model_pkey PRIMARY KEY (id),
    CONSTRAINT unique_provider_model_name UNIQUE (tenant_id, provider_name, model_name, model_type)
);
CREATE INDEX provider_model_tenant_id_provider_idx ON public.provider_models USING btree (tenant_id, provider_name);

CREATE TABLE public.provider_model_credentials (
    id uuid DEFAULT uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    provider_name character varying(255) NOT NULL,
    model_name character varying(255) NOT NULL,
    model_type character varying(40) NOT NULL,
    credential_name character varying(255) NOT NULL,
    encrypted_config text NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT provider_model_credential_pkey PRIMARY KEY (id)
);
CREATE INDEX provider_model_credential_tenant_provider_model_idx ON public.provider_model_credentials USING btree (tenant_id, provider_name, model_name, model_type);

CREATE TABLE public.provider_model_settings (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    provider_name character varying(255) NOT NULL,
    model_name character varying(255) NOT NULL,
    model_type character varying(40) NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    load_balancing_enabled boolean DEFAULT false NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    CONSTRAINT provider_model_setting_pkey PRIMARY KEY (id)
);
CREATE INDEX provider_model_setting_tenant_provider_model_idx ON public.provider_model_settings USING btree (tenant_id, provider_name, model_type);

CREATE TABLE public.tenant_default_models (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    provider_name character varying(255) NOT NULL,
    model_name character varying(255) NOT NULL,
    model_type character varying(40) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    CONSTRAINT tenant_default_model_pkey PRIMARY KEY (id),
    CONSTRAINT unique_tenant_default_model_type UNIQUE (tenant_id, model_type)
);
CREATE INDEX tenant_default_model_tenant_id_provider_type_idx ON public.tenant_default_models USING btree (tenant_id, provider_name, model_type);

CREATE TABLE public.tool_builtin_providers (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid,
    user_id uuid NOT NULL,
    provider character varying(256) NOT NULL,
    encrypted_credentials text,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    expires_at bigint DEFAULT '-1'::integer NOT NULL,
    name character varying(256) DEFAULT 'API KEY 1'::character varying NOT NULL,
    is_default boolean DEFAULT false NOT NULL,
    credential_type character varying(32) DEFAULT 'api-key'::character varying NOT NULL,
    visibility character varying(40) DEFAULT 'all_team_members'::character varying NOT NULL,
    CONSTRAINT tool_builtin_provider_pkey PRIMARY KEY (id),
    CONSTRAINT unique_builtin_tool_provider UNIQUE (tenant_id, provider, name)
);
CREATE UNIQUE INDEX tool_builtin_provider_backup_pkey ON public.tool_builtin_providers USING btree (id);
CREATE UNIQUE INDEX unique_builtin_tool_provider_backup ON public.tool_builtin_providers USING btree (tenant_id, provider, name);

CREATE TABLE public.tool_api_providers (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    name character varying(255) NOT NULL,
    schema text NOT NULL,
    schema_type_str character varying(40) NOT NULL,
    user_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    tools_str text NOT NULL,
    icon character varying(255) NOT NULL,
    credentials_str text NOT NULL,
    description text NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    privacy_policy character varying(255),
    custom_disclaimer text NOT NULL,
    CONSTRAINT tool_api_provider_pkey PRIMARY KEY (id),
    CONSTRAINT unique_api_tool_provider UNIQUE (name, tenant_id)
);

CREATE TABLE public.tool_mcp_providers (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    name character varying(40) NOT NULL,
    server_identifier character varying(64) NOT NULL,
    server_url text NOT NULL,
    server_url_hash character varying(64) NOT NULL,
    icon character varying(255),
    tenant_id uuid NOT NULL,
    user_id uuid NOT NULL,
    encrypted_credentials text,
    authed boolean NOT NULL,
    tools text NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    timeout double precision DEFAULT 30 NOT NULL,
    sse_read_timeout double precision DEFAULT 300 NOT NULL,
    encrypted_headers text,
    identity_mode character varying(32) DEFAULT 'off'::character varying NOT NULL,
    CONSTRAINT tool_mcp_provider_pkey PRIMARY KEY (id),
    CONSTRAINT unique_mcp_provider_name UNIQUE (tenant_id, name),
    CONSTRAINT unique_mcp_provider_server_identifier UNIQUE (tenant_id, server_identifier),
    CONSTRAINT unique_mcp_provider_server_url UNIQUE (tenant_id, server_url_hash)
);

CREATE TABLE public.datasets (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    name character varying(255) NOT NULL,
    description text,
    provider character varying(255) DEFAULT 'vendor'::character varying NOT NULL,
    permission character varying(255) DEFAULT 'only_me'::character varying NOT NULL,
    data_source_type character varying(255),
    indexing_technique character varying(255),
    index_struct text,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_by uuid,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    embedding_model character varying(255) DEFAULT 'text-embedding-ada-002'::character varying,
    embedding_model_provider character varying(255) DEFAULT 'openai'::character varying,
    collection_binding_id uuid,
    retrieval_model jsonb,
    built_in_field_enabled boolean DEFAULT false NOT NULL,
    keyword_number integer DEFAULT 10,
    icon_info jsonb,
    runtime_mode character varying(255) DEFAULT 'general'::character varying,
    pipeline_id uuid,
    chunk_structure character varying(255),
    enable_api boolean DEFAULT true NOT NULL,
    is_multimodal boolean DEFAULT false NOT NULL,
    summary_index_setting jsonb,
    maintainer uuid,
    CONSTRAINT dataset_pkey PRIMARY KEY (id)
);
CREATE INDEX dataset_tenant_idx ON public.datasets USING btree (tenant_id);
CREATE INDEX idx_datasets_on_indexing_technique ON public.datasets USING btree (indexing_technique);
CREATE INDEX retrieval_model_idx ON public.datasets USING gin (retrieval_model);

CREATE TABLE public.documents (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    dataset_id uuid NOT NULL,
    position integer NOT NULL,
    data_source_type character varying(255) NOT NULL,
    data_source_info text,
    dataset_process_rule_id uuid,
    batch character varying(255) NOT NULL,
    name character varying(255) NOT NULL,
    created_from character varying(255) NOT NULL,
    created_by uuid NOT NULL,
    created_api_request_id uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    processing_started_at timestamp without time zone,
    word_count integer,
    parsing_completed_at timestamp without time zone,
    cleaning_completed_at timestamp without time zone,
    splitting_completed_at timestamp without time zone,
    tokens integer,
    indexing_latency double precision,
    completed_at timestamp without time zone,
    paused_by uuid,
    paused_at timestamp without time zone,
    error text,
    stopped_at timestamp without time zone,
    indexing_status character varying(255) DEFAULT 'waiting'::character varying NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    disabled_at timestamp without time zone,
    disabled_by uuid,
    archived boolean DEFAULT false NOT NULL,
    archived_reason character varying(255),
    archived_by uuid,
    archived_at timestamp without time zone,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    doc_type character varying(40),
    doc_metadata jsonb,
    file_id text,
    is_paused boolean DEFAULT false,
    doc_form character varying(255) DEFAULT 'text_model'::character varying NOT NULL,
    doc_language character varying(255),
    need_summary boolean DEFAULT false,
    CONSTRAINT document_pkey PRIMARY KEY (id)
);
CREATE INDEX document_dataset_id_idx ON public.documents USING btree (dataset_id);
CREATE INDEX document_is_paused_idx ON public.documents USING btree (is_paused);
CREATE INDEX document_metadata_idx ON public.documents USING gin (doc_metadata);
CREATE INDEX document_tenant_idx ON public.documents USING btree (tenant_id);

CREATE TABLE public.document_segments (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    dataset_id uuid NOT NULL,
    document_id uuid NOT NULL,
    position integer NOT NULL,
    content text NOT NULL,
    word_count integer NOT NULL,
    tokens integer NOT NULL,
    keywords json,
    index_node_id character varying(255),
    index_node_hash character varying(255),
    hit_count integer NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    disabled_at timestamp without time zone,
    disabled_by uuid,
    "status" character varying(255) DEFAULT 'waiting'::character varying NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    indexing_at timestamp without time zone,
    completed_at timestamp without time zone,
    error text,
    stopped_at timestamp without time zone,
    answer text,
    updated_by uuid,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    CONSTRAINT document_segment_pkey PRIMARY KEY (id)
);
CREATE INDEX document_segment_dataset_id_idx ON public.document_segments USING btree (dataset_id);
CREATE INDEX document_segment_dataset_node_idx ON public.document_segments USING btree (dataset_id, index_node_id);
CREATE INDEX document_segment_document_id_idx ON public.document_segments USING btree (document_id);
CREATE INDEX document_segment_tenant_dataset_idx ON public.document_segments USING btree (dataset_id, tenant_id);
CREATE INDEX document_segment_tenant_document_idx ON public.document_segments USING btree (document_id, tenant_id);
CREATE INDEX document_segment_tenant_idx ON public.document_segments USING btree (tenant_id);
CREATE INDEX document_segments_index_node_id_index ON public.document_segments USING btree (index_node_id);
CREATE INDEX idx_document_segments_on_tenant_document_completed_enabled ON public.document_segments USING btree (tenant_id, document_id, completed_at, enabled);

CREATE TABLE public.app_dataset_joins (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    app_id uuid NOT NULL,
    dataset_id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT app_dataset_join_pkey PRIMARY KEY (id)
);
CREATE INDEX app_dataset_join_app_dataset_idx ON public.app_dataset_joins USING btree (dataset_id, app_id);

CREATE TABLE public.agents (
    id uuid DEFAULT uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    name character varying(255) NOT NULL,
    description text NOT NULL,
    icon_type character varying(32),
    icon character varying(255),
    icon_background character varying(255),
    agent_kind character varying(32) DEFAULT 'dify_agent'::character varying NOT NULL,
    scope character varying(32) NOT NULL,
    source character varying(32) NOT NULL,
    app_id uuid,
    workflow_id uuid,
    workflow_node_id character varying(255),
    active_config_snapshot_id uuid,
    "status" character varying(32) DEFAULT 'active'::character varying NOT NULL,
    roster_unique_name character varying(255) GENERATED ALWAYS AS (
        CASE WHEN scope = 'roster' AND status = 'active' THEN name ELSE NULL END
    ) STORED,
    created_by uuid,
    updated_by uuid,
    archived_by uuid,
    archived_at timestamp without time zone,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    "role" character varying(64),
    active_config_has_model boolean DEFAULT false NOT NULL,
    backing_app_id uuid,
    active_config_is_published boolean DEFAULT false NOT NULL,
    difyctl_pat_id uuid,
    difyctl_pat_encrypted text,
    CONSTRAINT agent_pkey PRIMARY KEY (id),
    CONSTRAINT agents_tenant_id_key UNIQUE (tenant_id, roster_unique_name)
);
CREATE INDEX agent_active_config_snapshot_id_idx ON public.agents USING btree (active_config_snapshot_id);
CREATE INDEX agent_tenant_app_id_idx ON public.agents USING btree (tenant_id, app_id);
CREATE INDEX agent_tenant_backing_app_id_idx ON public.agents USING btree (tenant_id, backing_app_id);
CREATE INDEX agent_tenant_invitable_idx ON public.agents USING btree (tenant_id, active_config_has_model) WHERE (((status)::text = 'active'::text) AND (active_config_has_model = true));
CREATE INDEX agent_tenant_scope_idx ON public.agents USING btree (tenant_id, scope);
CREATE INDEX agent_tenant_updated_at_idx ON public.agents USING btree (tenant_id, updated_at);
CREATE INDEX agent_tenant_workflow_id_idx ON public.agents USING btree (tenant_id, workflow_id);

CREATE TABLE public.agent_config_snapshots (
    id uuid DEFAULT uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    version integer NOT NULL,
    config_snapshot text NOT NULL,
    summary text,
    version_note text,
    created_by uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    home_snapshot_id uuid,
    CONSTRAINT agent_config_snapshot_pkey PRIMARY KEY (id),
    CONSTRAINT agent_config_snapshot_agent_version_unique UNIQUE (agent_id, version)
);
CREATE INDEX agent_config_snapshot_tenant_agent_created_at_idx ON public.agent_config_snapshots USING btree (tenant_id, agent_id, created_at);
CREATE INDEX agent_config_snapshot_tenant_created_at_idx ON public.agent_config_snapshots USING btree (tenant_id, created_at);

CREATE TABLE public.workflow_agent_node_bindings (
    id uuid DEFAULT uuidv7() NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    workflow_id uuid NOT NULL,
    node_id character varying(255) NOT NULL,
    binding_type character varying(32) NOT NULL,
    agent_id uuid,
    current_snapshot_id uuid,
    node_job_config text NOT NULL,
    created_by uuid,
    updated_by uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    workflow_version character varying(255) NOT NULL,
    binding_epoch character varying(64),
    external_job_config jsonb DEFAULT '{}'::jsonb NOT NULL,
    original_reference jsonb,
    CONSTRAINT workflow_agent_node_binding_pkey PRIMARY KEY (id),
    CONSTRAINT workflow_agent_node_binding_node_version_unique UNIQUE (tenant_id, workflow_id, workflow_version, node_id)
);
CREATE INDEX workflow_agent_node_binding_agent_idx ON public.workflow_agent_node_bindings USING btree (tenant_id, agent_id);
CREATE INDEX workflow_agent_node_binding_app_idx ON public.workflow_agent_node_bindings USING btree (tenant_id, app_id);
CREATE INDEX workflow_agent_node_binding_current_snapshot_idx ON public.workflow_agent_node_bindings USING btree (tenant_id, current_snapshot_id);
CREATE INDEX workflow_agent_node_binding_workflow_version_idx ON public.workflow_agent_node_bindings USING btree (tenant_id, workflow_id, workflow_version);

CREATE TABLE public.trace_app_config (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    app_id uuid NOT NULL,
    tracing_provider character varying(255),
    tracing_config json,
    created_at timestamp without time zone DEFAULT now() NOT NULL,
    updated_at timestamp without time zone DEFAULT now() NOT NULL,
    is_active boolean DEFAULT true NOT NULL,
    CONSTRAINT trace_app_config_pkey PRIMARY KEY (id)
);
CREATE INDEX trace_app_config_app_id_idx ON public.trace_app_config USING btree (app_id);
CREATE UNIQUE INDEX trace_app_config_app_provider_uq ON public.trace_app_config USING btree (app_id, tracing_provider);

-- Dify 1.21.1 supplement. PostgreSQL migrations take precedence over ORM defaults
-- and lengths, including the unbounded varchar columns from 64b051264f32.

-- Console installation state (64b051264f32, 6f5a9c2d8e1b, a84d72e9c61f).
CREATE TABLE public.dify_setups (
    version character varying(255) NOT NULL,
    setup_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    instance_id character varying(255),
    install_reported_at timestamp without time zone,
    last_heartbeat_at timestamp without time zone,
    deployment_credential_key_ref text,
    CONSTRAINT dify_setup_pkey PRIMARY KEY (version)
);

-- Service API keys and credential permissions.
CREATE TABLE public.resource_access_tokens (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    name character varying(255) NOT NULL,
    track_id character varying(32) NOT NULL,
    token character varying(255) NOT NULL,
    created_by uuid NOT NULL,
    last_used_at timestamp without time zone,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    CONSTRAINT resource_access_token_pkey PRIMARY KEY (id)
);
CREATE INDEX resource_access_token_tenant_idx ON public.resource_access_tokens USING btree (tenant_id);
CREATE UNIQUE INDEX resource_access_token_token_idx ON public.resource_access_tokens USING btree (token);
CREATE UNIQUE INDEX resource_access_token_track_id_idx ON public.resource_access_tokens USING btree (track_id);

CREATE TABLE public.resource_access_tokens_relation (
    id uuid NOT NULL,
    token_id uuid NOT NULL,
    resource_type character varying(16) NOT NULL,
    app_id uuid,
    dataset_id uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    CONSTRAINT resource_access_token_relation_pkey PRIMARY KEY (id),
    CONSTRAINT resource_access_token_relation_app_unique UNIQUE (token_id, resource_type, app_id),
    CONSTRAINT resource_access_token_relation_dataset_unique UNIQUE (token_id, resource_type, dataset_id),
    CONSTRAINT resource_access_tokens_relation_resource_access_token_r_b8dd CHECK (
        (resource_type = 'app' AND app_id IS NOT NULL AND dataset_id IS NULL)
        OR (resource_type = 'knowledge' AND dataset_id IS NOT NULL AND app_id IS NULL)
    )
);
CREATE INDEX resource_access_token_relation_app_idx ON public.resource_access_tokens_relation USING btree (app_id);
CREATE INDEX resource_access_token_relation_dataset_idx ON public.resource_access_tokens_relation USING btree (dataset_id);
CREATE INDEX resource_access_token_relation_token_idx ON public.resource_access_tokens_relation USING btree (token_id);

CREATE TABLE public.credential_permissions (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    credential_id uuid NOT NULL,
    credential_type character varying(40) NOT NULL,
    account_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    has_permission boolean DEFAULT true NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT credential_permission_pkey PRIMARY KEY (id)
);
CREATE INDEX idx_credential_permissions_account_id ON public.credential_permissions USING btree (account_id);
CREATE INDEX idx_credential_permissions_credential ON public.credential_permissions USING btree (credential_id, credential_type);
CREATE INDEX idx_credential_permissions_tenant_id ON public.credential_permissions USING btree (tenant_id);

-- Plugin triggers.
CREATE TABLE public.trigger_subscriptions (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    name character varying(255) NOT NULL,
    tenant_id uuid NOT NULL,
    user_id uuid NOT NULL,
    provider_id character varying(255) NOT NULL,
    endpoint_id character varying(255) NOT NULL,
    parameters json NOT NULL,
    properties json NOT NULL,
    credentials json NOT NULL,
    credential_type character varying(50) NOT NULL,
    credential_expires_at integer NOT NULL,
    expires_at integer NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    visibility character varying(40) DEFAULT 'all_team_members'::character varying NOT NULL,
    CONSTRAINT trigger_provider_pkey PRIMARY KEY (id),
    CONSTRAINT unique_trigger_provider UNIQUE (tenant_id, provider_id, name)
);
CREATE UNIQUE INDEX idx_trigger_providers_endpoint ON public.trigger_subscriptions USING btree (endpoint_id);
CREATE INDEX idx_trigger_providers_tenant_endpoint ON public.trigger_subscriptions USING btree (tenant_id, endpoint_id);
CREATE INDEX idx_trigger_providers_tenant_provider ON public.trigger_subscriptions USING btree (tenant_id, provider_id);

-- Workflow publication, node debugging and offloaded output.
CREATE TABLE public.workflow_version_counters (
    app_id uuid NOT NULL,
    last_version_number integer NOT NULL,
    CONSTRAINT workflow_version_counter_pkey PRIMARY KEY (app_id)
);

CREATE TABLE public.workflow_draft_variables (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    app_id uuid NOT NULL,
    last_edited_at timestamp without time zone,
    node_id character varying(255) NOT NULL,
    name character varying(255) NOT NULL,
    description character varying(255) NOT NULL,
    selector character varying(255) NOT NULL,
    value_type character varying(20) NOT NULL,
    value text NOT NULL,
    visible boolean NOT NULL,
    editable boolean NOT NULL,
    node_execution_id uuid,
    file_id uuid,
    is_default_value boolean DEFAULT false NOT NULL,
    user_id uuid,
    CONSTRAINT workflow_draft_variables_pkey PRIMARY KEY (id)
);
CREATE INDEX workflow_draft_variable_file_id_idx ON public.workflow_draft_variables USING btree (file_id);
CREATE UNIQUE INDEX workflow_draft_variables_app_id_user_id_key ON public.workflow_draft_variables USING btree (app_id, user_id, node_id, name);

CREATE TABLE public.workflow_draft_variable_files (
    id uuid DEFAULT uuidv7() NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    user_id uuid NOT NULL,
    upload_file_id uuid NOT NULL,
    size bigint NOT NULL,
    length integer,
    value_type character varying(20) NOT NULL,
    CONSTRAINT workflow_draft_variable_files_pkey PRIMARY KEY (id)
);
CREATE INDEX workflow_draft_variable_files_upload_file_id_idx ON public.workflow_draft_variable_files USING btree (upload_file_id);

CREATE TABLE public.workflow_node_execution_offload (
    id uuid DEFAULT uuidv7() NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    node_execution_id uuid,
    type character varying(20) NOT NULL,
    file_id uuid NOT NULL,
    CONSTRAINT workflow_node_execution_offload_pkey PRIMARY KEY (id),
    CONSTRAINT workflow_node_execution_offload_node_execution_id_key UNIQUE (node_execution_id, type)
);
CREATE INDEX workflow_node_execution_offload_file_id_idx ON public.workflow_node_execution_offload USING btree (file_id);

-- Human input (v1) delivery, submission and file uploads.
CREATE TABLE public.execution_extra_contents (
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    type character varying(30) NOT NULL,
    workflow_run_id uuid NOT NULL,
    message_id uuid,
    form_id uuid,
    CONSTRAINT execution_extra_contents_pkey PRIMARY KEY (id)
);
CREATE INDEX execution_extra_contents_message_id_idx ON public.execution_extra_contents USING btree (message_id);
CREATE INDEX execution_extra_contents_workflow_run_id_idx ON public.execution_extra_contents USING btree (workflow_run_id);

CREATE TABLE public.human_input_form_deliveries (
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    form_id uuid NOT NULL,
    delivery_method_type character varying(20) NOT NULL,
    delivery_config_id uuid,
    channel_payload text NOT NULL,
    CONSTRAINT human_input_form_deliveries_pkey PRIMARY KEY (id)
);
CREATE INDEX human_input_form_deliveries_form_id_idx ON public.human_input_form_deliveries USING btree (form_id);

CREATE TABLE public.human_input_form_recipients (
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    form_id uuid NOT NULL,
    delivery_id uuid NOT NULL,
    recipient_type character varying(20) NOT NULL,
    recipient_payload text NOT NULL,
    access_token character varying(32) NOT NULL,
    CONSTRAINT human_input_form_recipients_pkey PRIMARY KEY (id),
    CONSTRAINT human_input_form_recipients_access_token_key UNIQUE (access_token)
);
CREATE INDEX human_input_form_recipients_delivery_id_idx ON public.human_input_form_recipients USING btree (delivery_id);
CREATE INDEX human_input_form_recipients_form_id_idx ON public.human_input_form_recipients USING btree (form_id);

CREATE TABLE public.human_input_form_upload_tokens (
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    form_id uuid NOT NULL,
    recipient_id uuid NOT NULL,
    token character varying(255) NOT NULL,
    CONSTRAINT human_input_form_upload_tokens_pkey PRIMARY KEY (id),
    CONSTRAINT human_input_form_upload_tokens_token_key UNIQUE (token)
);
CREATE INDEX human_input_form_upload_tokens_form_id_idx ON public.human_input_form_upload_tokens USING btree (form_id);

CREATE TABLE public.human_input_form_upload_files (
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    form_id uuid NOT NULL,
    upload_file_id uuid NOT NULL,
    upload_token_id uuid NOT NULL,
    CONSTRAINT human_input_form_upload_files_pkey PRIMARY KEY (id),
    CONSTRAINT human_input_form_upload_files_upload_file_id_key UNIQUE (upload_file_id)
);
CREATE INDEX human_input_form_upload_files_form_id_idx ON public.human_input_form_upload_files USING btree (form_id);
CREATE INDEX human_input_form_upload_files_upload_token_id_idx ON public.human_input_form_upload_files USING btree (upload_token_id);

-- Agent runtime and message history.
CREATE TABLE public.agent_home_snapshots (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    snapshot_ref character varying(255) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    status character varying(32) DEFAULT 'active'::character varying NOT NULL,
    retired_at timestamp without time zone,
    CONSTRAINT agent_home_snapshot_pkey PRIMARY KEY (id)
);
CREATE INDEX agent_home_snapshot_status_retired_idx ON public.agent_home_snapshots USING btree (status, retired_at);
CREATE INDEX agent_home_snapshot_tenant_agent_idx ON public.agent_home_snapshots USING btree (tenant_id, agent_id);

CREATE TABLE public.agent_workspaces (
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    owner_type character varying(32) NOT NULL,
    owner_id uuid NOT NULL,
    owner_scope_key character varying(255) NOT NULL,
    backend_workspace_ref character varying(255) NOT NULL,
    status character varying(32) DEFAULT 'active'::character varying NOT NULL,
    active_guard smallint DEFAULT '1'::smallint,
    retired_at timestamp without time zone,
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT agent_workspace_pkey PRIMARY KEY (id)
);
CREATE UNIQUE INDEX agent_workspace_owner_active_unique ON public.agent_workspaces USING btree (tenant_id, owner_type, owner_id, owner_scope_key, active_guard);
CREATE INDEX agent_workspace_status_retired_idx ON public.agent_workspaces USING btree (status, retired_at);
CREATE INDEX agent_workspace_tenant_app_status_idx ON public.agent_workspaces USING btree (tenant_id, app_id, status);
CREATE INDEX agent_workspace_tenant_status_idx ON public.agent_workspaces USING btree (tenant_id, status);

CREATE TABLE public.agent_workspace_bindings (
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    base_home_snapshot_id uuid,
    agent_config_version_id uuid NOT NULL,
    agent_config_version_kind character varying(32) NOT NULL,
    backend_binding_ref character varying(255) NOT NULL,
    session_snapshot text,
    status character varying(32) DEFAULT 'active'::character varying NOT NULL,
    retired_at timestamp without time zone,
    pending_form_id uuid,
    pending_tool_call_id character varying(255),
    id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT agent_workspace_binding_pkey PRIMARY KEY (id)
);
CREATE INDEX agent_workspace_binding_agent_status_idx ON public.agent_workspace_bindings USING btree (tenant_id, agent_id, status);
CREATE INDEX agent_workspace_binding_status_retired_idx ON public.agent_workspace_bindings USING btree (status, retired_at);
CREATE INDEX agent_workspace_binding_workspace_status_idx ON public.agent_workspace_bindings USING btree (tenant_id, workspace_id, status);

CREATE TABLE public.message_agent_thoughts (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    message_id uuid NOT NULL,
    message_chain_id uuid,
    "position" integer NOT NULL,
    thought text,
    tool text,
    tool_input text,
    observation text,
    tool_process_data text,
    message text,
    message_token integer,
    message_unit_price numeric,
    answer text,
    answer_token integer,
    answer_unit_price numeric,
    tokens integer,
    total_price numeric,
    currency character varying,
    latency double precision,
    created_by_role character varying NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    message_price_unit numeric(10,7) DEFAULT 0.001 NOT NULL,
    answer_price_unit numeric(10,7) DEFAULT 0.001 NOT NULL,
    message_files text,
    tool_labels_str text DEFAULT '{}'::text NOT NULL,
    tool_meta_str text DEFAULT '{}'::text NOT NULL,
    CONSTRAINT message_agent_thought_pkey PRIMARY KEY (id)
);
CREATE INDEX message_agent_thought_message_chain_id_idx ON public.message_agent_thoughts USING btree (message_chain_id);
CREATE INDEX message_agent_thought_message_id_idx ON public.message_agent_thoughts USING btree (message_id);

-- Legacy knowledge permissions, ingestion, indexing and retrieval.
-- A key with only space bindings must not become tenant-wide for legacy datasets.
-- Retain both binding kinds. Omit only the FK to the out-of-scope KnowledgeFS table.
CREATE TABLE public.dataset_api_token_bindings (
    id uuid NOT NULL,
    api_token_id uuid NOT NULL,
    dataset_id uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    resource_type character varying(32) DEFAULT 'dataset'::character varying NOT NULL,
    control_space_id uuid,
    CONSTRAINT dataset_api_token_binding_pkey PRIMARY KEY (id),
    CONSTRAINT dataset_api_token_binding_space_unique UNIQUE (api_token_id, control_space_id),
    CONSTRAINT dataset_api_token_binding_unique UNIQUE (api_token_id, dataset_id),
    CONSTRAINT dataset_api_token_bindings_dataset_api_token_binding_re_89f4 CHECK (
        (resource_type = 'dataset' AND dataset_id IS NOT NULL AND control_space_id IS NULL)
        OR (resource_type = 'knowledge_fs_space' AND control_space_id IS NOT NULL AND dataset_id IS NULL)
    ),
    CONSTRAINT dataset_api_token_binding_dataset_fkey FOREIGN KEY (dataset_id) REFERENCES public.datasets(id) ON DELETE CASCADE,
    CONSTRAINT dataset_api_token_binding_token_fkey FOREIGN KEY (api_token_id) REFERENCES public.api_tokens(id) ON DELETE CASCADE
);
CREATE INDEX dataset_api_token_binding_dataset_idx ON public.dataset_api_token_bindings USING btree (dataset_id);
CREATE INDEX dataset_api_token_binding_space_idx ON public.dataset_api_token_bindings USING btree (control_space_id);
CREATE INDEX dataset_api_token_binding_token_idx ON public.dataset_api_token_bindings USING btree (api_token_id);

CREATE TABLE public.dataset_permissions (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    dataset_id uuid NOT NULL,
    account_id uuid NOT NULL,
    has_permission boolean DEFAULT true NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    tenant_id uuid NOT NULL,
    CONSTRAINT dataset_permission_pkey PRIMARY KEY (id)
);
CREATE INDEX idx_dataset_permissions_account_id ON public.dataset_permissions USING btree (account_id);
CREATE INDEX idx_dataset_permissions_dataset_id ON public.dataset_permissions USING btree (dataset_id);
CREATE INDEX idx_dataset_permissions_tenant_id ON public.dataset_permissions USING btree (tenant_id);

CREATE TABLE public.dataset_process_rules (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    dataset_id uuid NOT NULL,
    mode character varying(255) DEFAULT 'automatic'::character varying NOT NULL,
    rules text,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    CONSTRAINT dataset_process_rule_pkey PRIMARY KEY (id)
);
CREATE INDEX dataset_process_rule_dataset_id_idx ON public.dataset_process_rules USING btree (dataset_id);

CREATE TABLE public.dataset_collection_bindings (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    provider_name character varying(255) NOT NULL,
    model_name character varying(255) NOT NULL,
    collection_name character varying(64) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    type character varying(40) DEFAULT 'dataset'::character varying NOT NULL,
    CONSTRAINT dataset_collection_bindings_pkey PRIMARY KEY (id)
);
CREATE INDEX provider_model_name_idx ON public.dataset_collection_bindings USING btree (provider_name, model_name);

CREATE TABLE public.dataset_keyword_tables (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    dataset_id uuid NOT NULL,
    keyword_table text NOT NULL,
    data_source_type character varying(255) DEFAULT 'database'::character varying NOT NULL,
    CONSTRAINT dataset_keyword_table_pkey PRIMARY KEY (id),
    CONSTRAINT dataset_keyword_tables_dataset_id_key UNIQUE (dataset_id)
);
CREATE INDEX dataset_keyword_table_dataset_id_idx ON public.dataset_keyword_tables USING btree (dataset_id);

CREATE TABLE public.embeddings (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    hash character varying(64) NOT NULL,
    embedding bytea NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    model_name character varying(255) DEFAULT 'text-embedding-ada-002'::character varying NOT NULL,
    provider_name character varying(255) DEFAULT ''::character varying NOT NULL,
    CONSTRAINT embedding_pkey PRIMARY KEY (id),
    CONSTRAINT embedding_hash_idx UNIQUE (model_name, hash, provider_name)
);
CREATE INDEX created_at_idx ON public.embeddings USING btree (created_at);

CREATE TABLE public.child_chunks (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    dataset_id uuid NOT NULL,
    document_id uuid NOT NULL,
    segment_id uuid NOT NULL,
    "position" integer NOT NULL,
    content text NOT NULL,
    word_count integer NOT NULL,
    index_node_id character varying(255),
    index_node_hash character varying(255),
    type character varying(255) DEFAULT 'automatic'::character varying NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_by uuid,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    indexing_at timestamp without time zone,
    completed_at timestamp without time zone,
    error text,
    CONSTRAINT child_chunk_pkey PRIMARY KEY (id)
);
CREATE INDEX child_chunk_dataset_id_idx ON public.child_chunks USING btree (tenant_id, dataset_id, document_id, segment_id, index_node_id);
CREATE INDEX child_chunks_node_idx ON public.child_chunks USING btree (index_node_id, dataset_id);
CREATE INDEX child_chunks_segment_idx ON public.child_chunks USING btree (segment_id);

CREATE TABLE public.dataset_metadatas (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    dataset_id uuid NOT NULL,
    type character varying(255) NOT NULL,
    name character varying(255) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP(0) NOT NULL,
    created_by uuid NOT NULL,
    updated_by uuid,
    CONSTRAINT dataset_metadata_pkey PRIMARY KEY (id)
);
CREATE INDEX dataset_metadata_dataset_idx ON public.dataset_metadatas USING btree (dataset_id);
CREATE INDEX dataset_metadata_tenant_idx ON public.dataset_metadatas USING btree (tenant_id);

CREATE TABLE public.dataset_metadata_bindings (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    tenant_id uuid NOT NULL,
    dataset_id uuid NOT NULL,
    metadata_id uuid NOT NULL,
    document_id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    created_by uuid NOT NULL,
    CONSTRAINT dataset_metadata_binding_pkey PRIMARY KEY (id)
);
CREATE INDEX dataset_metadata_binding_dataset_idx ON public.dataset_metadata_bindings USING btree (dataset_id);
CREATE INDEX dataset_metadata_binding_document_idx ON public.dataset_metadata_bindings USING btree (document_id);
CREATE INDEX dataset_metadata_binding_metadata_idx ON public.dataset_metadata_bindings USING btree (metadata_id);
CREATE INDEX dataset_metadata_binding_tenant_idx ON public.dataset_metadata_bindings USING btree (tenant_id);

CREATE TABLE public.segment_attachment_bindings (
    id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    dataset_id uuid NOT NULL,
    document_id uuid NOT NULL,
    segment_id uuid NOT NULL,
    attachment_id uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT segment_attachment_binding_pkey PRIMARY KEY (id)
);
CREATE INDEX segment_attachment_binding_attachment_idx ON public.segment_attachment_bindings USING btree (attachment_id);
CREATE INDEX segment_attachment_binding_tenant_dataset_document_segment_idx ON public.segment_attachment_bindings USING btree (tenant_id, dataset_id, document_id, segment_id);

CREATE TABLE public.document_segment_summaries (
    id uuid NOT NULL,
    dataset_id uuid NOT NULL,
    document_id uuid NOT NULL,
    chunk_id uuid NOT NULL,
    summary_content text,
    summary_index_node_id character varying(255),
    summary_index_node_hash character varying(255),
    tokens integer,
    status character varying(32) DEFAULT 'generating'::character varying NOT NULL,
    error text,
    enabled boolean DEFAULT true NOT NULL,
    disabled_at timestamp without time zone,
    disabled_by uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT document_segment_summaries_pkey PRIMARY KEY (id)
);
CREATE INDEX document_segment_summaries_chunk_id_idx ON public.document_segment_summaries USING btree (chunk_id);
CREATE INDEX document_segment_summaries_dataset_id_idx ON public.document_segment_summaries USING btree (dataset_id);
CREATE INDEX document_segment_summaries_document_id_idx ON public.document_segment_summaries USING btree (document_id);
CREATE INDEX document_segment_summaries_status_idx ON public.document_segment_summaries USING btree (status);

CREATE TABLE public.dataset_queries (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    dataset_id uuid NOT NULL,
    content text NOT NULL,
    source character varying(255) NOT NULL,
    source_app_id uuid,
    created_by_role character varying NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT dataset_query_pkey PRIMARY KEY (id)
);
CREATE INDEX dataset_query_dataset_id_idx ON public.dataset_queries USING btree (dataset_id);

CREATE TABLE public.dataset_retriever_resources (
    id uuid DEFAULT uuid_generate_v4() NOT NULL,
    message_id uuid NOT NULL,
    "position" integer NOT NULL,
    dataset_id uuid NOT NULL,
    dataset_name text NOT NULL,
    document_id uuid,
    document_name text NOT NULL,
    data_source_type text,
    segment_id uuid,
    score double precision,
    content text NOT NULL,
    hit_count integer,
    word_count integer,
    segment_position integer,
    index_node_hash text,
    retriever_from text NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT dataset_retriever_resource_pkey PRIMARY KEY (id)
);
CREATE INDEX dataset_retriever_resource_message_id_idx ON public.dataset_retriever_resources USING btree (message_id);
