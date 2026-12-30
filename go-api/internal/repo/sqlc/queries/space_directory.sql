-- name: VisibleProductSpaces :many
SELECT c.id::text AS id,c.owner_account_id::text AS owner,coalesce(c.knowledge_space_id::text,'')::text AS remote,
 c.provisioning_key,c.resource_version,c.visibility,c.state,c.created_at,c.updated_at,c.icon_background,
 CASE WHEN c.owner_account_id=j.account_id THEN 'owner'
      WHEN c.visibility='only_me' THEN ''
      WHEN p.role IS NOT NULL THEN p.role
      WHEN c.visibility='all_team_members' THEN 'viewer'
      ELSE '' END::text AS local_role
FROM knowledge_fs_control_spaces c
JOIN tenant_account_joins j ON j.tenant_id=c.tenant_id AND j.account_id=sqlc.arg(actor)::text::uuid
JOIN accounts u ON u.id=j.account_id AND u.status='active'
LEFT JOIN knowledge_fs_control_space_permissions p ON p.tenant_id=c.tenant_id AND p.control_space_id=c.id
 AND p.account_id=j.account_id AND p.status='active'
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid
 AND ((sqlc.arg(control)::text='' AND c.state NOT IN ('deleting','deleted')) OR c.id::text=sqlc.arg(control)::text)
 AND (c.owner_account_id=j.account_id OR c.visibility='all_team_members'
      OR (c.visibility='partial_members' AND p.account_id IS NOT NULL))
 AND (coalesce(cardinality(sqlc.arg(creators)::text[]),0)=0 OR c.owner_account_id::text=ANY(sqlc.arg(creators)::text[]))
 AND (coalesce(cardinality(sqlc.arg(tags)::text[]),0)=0 OR EXISTS (
  SELECT 1 FROM knowledge_fs_space_tag_bindings b
  WHERE b.tenant_id=c.tenant_id AND b.control_space_id=c.id AND b.tag_id::text=ANY(sqlc.arg(tags)::text[])
 ))
ORDER BY c.created_at DESC,c.id DESC;

-- name: LinkedSpaceApps :many
SELECT control_space_id::text AS control,count(DISTINCT app_id)::bigint AS apps
FROM app_knowledge_fs_space_joins
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND status='active' AND control_space_id=ANY(sqlc.arg(controls)::text[]::uuid[])
GROUP BY control_space_id;
