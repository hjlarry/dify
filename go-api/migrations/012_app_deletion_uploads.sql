-- A process can die after unlinking upload metadata and before the object
-- store acknowledges removal. Retain at most one batch of tenant-scoped keys.
ALTER TABLE public.go_app_deletions
    ADD COLUMN IF NOT EXISTS pending_uploads text[] NOT NULL DEFAULT '{}';
