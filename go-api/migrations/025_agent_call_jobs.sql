-- The classic recovery task scans agent_calls.next_poll_at. Go owns its
-- wakeups separately, so both schedulers can run against the same ledger.
CREATE TABLE IF NOT EXISTS public.go_agent_call_jobs (
    call_id uuid PRIMARY KEY REFERENCES public.agent_calls(id) ON DELETE CASCADE,
    tenant_id uuid NOT NULL,
    due_at timestamp NOT NULL DEFAULT timezone('UTC', now()),
    event_cursor text NOT NULL DEFAULT '0-0',
    observer uuid
);
CREATE INDEX IF NOT EXISTS go_agent_call_jobs_due_idx ON public.go_agent_call_jobs (due_at, call_id);

-- Only a standalone upgrade can adopt unfinished native calls. During the
-- dual-backend window an existing row can still belong to a classic worker.
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM public.go_schema_migrations WHERE name='002_resume_knowledge.sql.deferred') THEN
        INSERT INTO public.go_agent_call_jobs (call_id, tenant_id, due_at, event_cursor, observer)
        SELECT id, tenant_id, coalesce(next_poll_at, created_at), coalesce(event_cursor,'0-0'), poll_token
        FROM public.agent_calls
        WHERE terminal_at IS NULL AND target_kind IN ('dify','temporary')
        ON CONFLICT DO NOTHING;
    END IF;
END $$;
