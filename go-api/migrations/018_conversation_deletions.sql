-- Commit the queue entry with the soft delete. After detaching records the
-- outstanding storage keys must survive both process death and app removal.
CREATE TABLE IF NOT EXISTS public.go_conversation_deletions (
    conversation_id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    app_id uuid NOT NULL,
    available_at timestamptz NOT NULL DEFAULT now(),
    lease uuid,
    attempt integer NOT NULL DEFAULT 0,
    object_keys text[]
);
CREATE INDEX IF NOT EXISTS go_conversation_deletions_due
    ON public.go_conversation_deletions (available_at,conversation_id);
