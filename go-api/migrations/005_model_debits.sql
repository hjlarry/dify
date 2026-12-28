-- Third-party free grants live in providers. Each invocation consumes its
-- terminal token count once, even if the transaction acknowledgement is lost.
CREATE TABLE IF NOT EXISTS public.go_model_debits (
    tenant_id uuid NOT NULL,
    request_id uuid NOT NULL,
    provider_id uuid NOT NULL,
    tokens bigint NOT NULL CHECK (tokens>=0),
    charged bigint NOT NULL CHECK (charged>=0 AND charged<=tokens),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id,request_id)
);
