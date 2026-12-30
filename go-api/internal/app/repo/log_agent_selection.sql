-- The same relation drives the preview and ordered ID stream. A row
-- matching overlapping source selectors appears once per message or node.
WITH incoming AS MATERIALIZED (
 SELECT k.context_id,k.id,x.parent_agent_id
 FROM agent_calls k
 JOIN conversations c ON c.id=k.context_id AND c.app_id=@app::text::uuid AND NOT c.is_deleted
 JOIN messages m ON m.id=k.id AND m.conversation_id=c.id AND m.app_id=c.app_id
 LEFT JOIN agent_call_contexts x ON x.id=k.context_id AND x.tenant_id=k.tenant_id
  AND x.target_kind=k.target_kind AND x.target_id=k.target_id
 WHERE k.tenant_id=@tenant::text::uuid AND k.target_kind='dify' AND k.target_id=@agent::text::uuid
), selected AS (
 SELECT false AS workflow,c.id AS log_id,m.id AS row_id,m.created_at
 FROM messages m JOIN conversations c ON c.id=m.conversation_id AND c.app_id=m.app_id
 JOIN apps a ON a.id=c.app_id AND a.tenant_id=@tenant::text::uuid
 WHERE m.app_id=@app::text::uuid
 AND (@start_at::timestamp IS NULL OR m.created_at>=@start_at::timestamp)
 AND (@end_at::timestamp IS NULL OR m.created_at<@end_at::timestamp)
 AND (NOT @filtered::boolean OR c.from_end_user_id=ANY(@users::text[]::uuid[]) OR c.from_account_id=ANY(@accounts::text[]::uuid[]))
 AND (m.invoke_from=ANY(@invokes::text[]) OR (
  (m.invoke_from<>'debugger' OR (m.invoke_from IS NULL AND EXISTS(SELECT FROM incoming k WHERE k.id=m.id)))
  AND ('webapp'=ANY(@scopes::text[])
   OR ('direct'=ANY(@scopes::text[]) AND NOT EXISTS(SELECT FROM incoming k WHERE k.context_id=c.id))
   OR ('caller'=ANY(@scopes::text[]) AND EXISTS(
    SELECT FROM incoming k WHERE k.context_id=c.id AND k.parent_agent_id=ANY(@callers::text[]::uuid[]))))))
 UNION ALL
 SELECT true,n.id,n.id,n.created_at
 FROM go_workflow_agent_executions b JOIN workflow_node_executions n ON n.id=b.execution_id AND n.tenant_id=b.tenant_id
 WHERE b.tenant_id=@tenant::text::uuid AND b.agent_id=@agent::text::uuid
 AND (@start_at::timestamp IS NULL OR n.created_at>=@start_at::timestamp)
 AND (@end_at::timestamp IS NULL OR n.created_at<@end_at::timestamp)
 AND (NOT @filtered::boolean OR (n.created_by_role IN ('end_user','end-user') AND n.created_by=ANY(@users::text[]::uuid[]))
      OR (n.created_by_role='account' AND n.created_by=ANY(@accounts::text[]::uuid[])))
 AND ('workflow'=ANY(@scopes::text[]) OR 'workflow:'||b.app_id::text=ANY(@scopes::text[])
      OR 'workflow:'||b.app_id::text||':'||b.workflow_id::text||':'||b.workflow_version||':'||b.node_id=ANY(@scopes::text[]))
)
