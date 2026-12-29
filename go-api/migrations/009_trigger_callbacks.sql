-- A single callback may serve multiple events, workflows and debug listeners.
-- Keep the signed request out of workflow logs. Subscription credentials are
-- always read afresh from trigger_subscriptions by the owning tenant.
CREATE TABLE IF NOT EXISTS public.go_trigger_callbacks (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    subscription_id uuid NOT NULL,
    endpoint_id text NOT NULL,
    provider_id text NOT NULL,
    identifier text NOT NULL,
    session_id text NOT NULL,
    request_bytes bytea NOT NULL,
    payload bytea NOT NULL,
    expires_at timestamptz NOT NULL DEFAULT now() + interval '5 minutes'
);
CREATE INDEX IF NOT EXISTS go_trigger_callback_expiry ON public.go_trigger_callbacks(expires_at);

-- An expired 'claimed' job is safe to reclaim. An expired 'invoking' job
-- can only be settled, never sent to the plugin a second time.
CREATE TABLE IF NOT EXISTS public.go_trigger_deliveries (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    callback_id uuid NOT NULL REFERENCES public.go_trigger_callbacks(id),
    app_id uuid NOT NULL,
    workflow_id uuid NOT NULL,
    node_id text NOT NULL,
    event_name text NOT NULL,
    state text NOT NULL DEFAULT 'ready' CHECK(state IN ('ready','claimed','invoking','admitting')),
    lease uuid,
    available_at timestamptz NOT NULL DEFAULT now(),
    reservation text NOT NULL DEFAULT '',
    CHECK((state='ready') = (lease IS NULL))
);
CREATE INDEX IF NOT EXISTS go_trigger_delivery_due ON public.go_trigger_deliveries(available_at,id)
    WHERE state<>'admitting';
CREATE INDEX IF NOT EXISTS go_trigger_delivery_callback ON public.go_trigger_deliveries(callback_id);
