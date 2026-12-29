-- Read-only attribution shared by Agent statistics, logs and exports. Current
-- executions pin a binding ID. Pre-pin workflow tools use the nested workflow
-- version, or the only remaining binding when that workflow no longer exists.
-- Never resolve an explicit, stale binding against today's live Agent.
CREATE VIEW public.go_workflow_agent_executions AS
SELECT n.id AS execution_id,n.tenant_id,n.app_id,n.workflow_id,n.node_id,
       r.id AS run_id,r.app_id AS run_app_id,r.type AS run_type,r.created_at AS run_created_at,
       r.created_by AS run_creator,r.created_by_role AS run_creator_role,
       b.id AS binding_id,b.agent_id,b.workflow_version
FROM public.workflow_node_executions n
JOIN public.workflow_runs r ON r.id=n.workflow_run_id AND r.tenant_id=n.tenant_id
JOIN public.workflow_agent_node_bindings b
 ON b.tenant_id=n.tenant_id AND b.app_id=n.app_id AND b.workflow_id=n.workflow_id AND b.node_id=n.node_id
 AND (n.triggered_from='workflow-tool' OR (n.app_id=r.app_id AND n.workflow_id=r.workflow_id))
 AND CASE WHEN nullif(n.process_data,'')::json->>'workflow_agent_binding_id' IS NOT NULL
    THEN b.id::text=(n.process_data::json->>'workflow_agent_binding_id')
    ELSE b.workflow_version=CASE WHEN n.triggered_from<>'workflow-tool' THEN r.version
      ELSE coalesce(
        (SELECT w.version FROM public.workflows w
         WHERE w.tenant_id=n.tenant_id AND w.app_id=n.app_id AND w.id=n.workflow_id),
        (SELECT min(old.workflow_version) FROM public.workflow_agent_node_bindings old
         WHERE old.tenant_id=n.tenant_id AND old.app_id=n.app_id AND old.workflow_id=n.workflow_id
           AND old.node_id=n.node_id HAVING count(*)=1))
        END
    END
JOIN public.apps source_app ON source_app.tenant_id=b.tenant_id AND source_app.id=b.app_id
WHERE b.agent_id IS NOT NULL;
