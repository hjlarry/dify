-- Capture a failed plugin invocation's refund in the same transaction as
-- its terminal state. Billing deduplicates releases by reservation ID.
CREATE TABLE IF NOT EXISTS public.go_trigger_refunds (
    delivery_id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    reservation text NOT NULL,
    available_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS go_trigger_refunds_due ON public.go_trigger_refunds(available_at,delivery_id);
