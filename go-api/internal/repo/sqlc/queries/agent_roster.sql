-- name: InitRosterAgent :one
WITH seeded AS (
 INSERT INTO agents(tenant_id,app_id,backing_app_id,name,description,role,icon_type,icon,icon_background,
  agent_kind,scope,source,status,active_config_snapshot_id,active_config_has_model,active_config_is_published,created_by,updated_by)
 SELECT a.tenant_id,a.id,a.id,coalesce(nullif(sqlc.arg(roster_name)::text,''),a.name),a.description,sqlc.arg(role)::text,
  coalesce(sqlc.narg(roster_icon_type)::text,a.icon_type),
  CASE WHEN sqlc.narg(roster_icon_type)::text IS NULL THEN a.icon ELSE sqlc.narg(roster_icon)::text END,
  CASE WHEN sqlc.narg(roster_icon_type)::text IS NULL THEN a.icon_background ELSE sqlc.narg(roster_background)::text END,
  'dify_agent','roster',CASE WHEN sqlc.arg(imported)::boolean THEN 'imported' ELSE 'agent_app' END,'active',sqlc.arg(version_id)::text::uuid,sqlc.arg(has_model)::boolean,false,a.created_by,a.created_by
 FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.mode='agent'
 RETURNING id,tenant_id,description,active_config_snapshot_id,created_by
), version AS (
 INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot,summary,created_by)
 SELECT active_config_snapshot_id,tenant_id,id,1,sqlc.arg(config)::text,nullif(description,''),created_by FROM seeded
 RETURNING id,tenant_id,agent_id,created_by
)
INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation,created_by)
SELECT sqlc.arg(revision_id)::text::uuid,tenant_id,agent_id,id,1,CASE WHEN sqlc.arg(imported)::boolean THEN 'import_package' ELSE 'create_version' END,created_by FROM version
RETURNING agent_id::text AS agent;

-- name: LockAgentBuildOwner :one
SELECT coalesce(g.role,'')::text AS role,coalesce(g.app_id::text,'')::text AS app_id,g.scope,
 (g.active_config_snapshot_id IS NOT NULL AND (g.scope='workflow_only' OR EXISTS(
 SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id
  AND r.current_snapshot_id=g.active_config_snapshot_id
  AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')
 )))::boolean AS ready
FROM agents g
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid AND g.status='active'
 AND coalesce(g.backing_app_id,g.app_id)=sqlc.arg(app)::text::uuid AND g.agent_kind='dify_agent'
FOR UPDATE;

-- name: AgentDebugThread :one
SELECT c.id::text AS conversation,
 (SELECT count(*) FROM messages m WHERE m.conversation_id=c.id AND m.app_id=c.app_id) AS messages
FROM agent_debug_conversations d JOIN conversations c ON c.id=d.conversation_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.agent_id=sqlc.arg(agent)::text::uuid
 AND d.account_id=sqlc.arg(account)::text::uuid AND d.draft_type=sqlc.arg(draft_type)::text AND d.app_id=c.app_id
 AND c.app_id=sqlc.arg(app)::text::uuid AND c.from_source='console' AND c.from_account_id=d.account_id AND c.from_end_user_id IS NULL AND c.mode='agent' AND NOT c.is_deleted;

-- name: StartAgentDebugThread :one
WITH created AS (
 INSERT INTO conversations(app_id,model_id,mode,name,inputs,introduction,system_instruction,system_instruction_tokens,status,invoke_from,from_source,from_account_id)
 SELECT a.id,'','agent','Agent Debugging Conversation','{}','','',0,'normal','debugger','console',sqlc.arg(account)::text::uuid
 FROM apps a WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
  AND a.mode='agent' AND a.status='normal'
 RETURNING id,app_id,from_account_id
)
INSERT INTO agent_debug_conversations(tenant_id,agent_id,app_id,account_id,draft_type,conversation_id)
SELECT sqlc.arg(tenant)::text::uuid,sqlc.arg(agent)::text::uuid,app_id,from_account_id,sqlc.arg(draft_type)::text,id FROM created
ON CONFLICT (tenant_id,agent_id,account_id,draft_type) DO UPDATE
 SET app_id=excluded.app_id,conversation_id=excluded.conversation_id,updated_at=now()
RETURNING conversation_id::text AS conversation;

-- name: AgentRuntimeApplication :one
SELECT a.id::text AS app FROM agents g
JOIN apps a ON a.id=coalesce(g.backing_app_id,g.app_id) AND a.tenant_id=g.tenant_id AND a.mode='agent' AND a.status='normal'
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid
 AND g.agent_kind='dify_agent' AND g.status='active';

-- name: RosterDebugAgent :one
SELECT g.id::text AS agent FROM agents g
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.app_id=sqlc.arg(app)::text::uuid
 AND g.agent_kind='dify_agent' AND g.status='active' AND g.scope='roster' AND g.source IN ('agent_app','imported')
ORDER BY g.created_at DESC,g.id DESC LIMIT 1;
