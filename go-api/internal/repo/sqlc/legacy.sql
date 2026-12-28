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
