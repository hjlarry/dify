-- name: IssueFormUpload :execrows
INSERT INTO human_input_form_upload_tokens(id,tenant_id,app_id,form_id,recipient_id,token)
SELECT sqlc.arg(id)::text::uuid,f.tenant_id,f.app_id,f.id,r.id,sqlc.arg(grant_token)::text
FROM human_input_forms f JOIN human_input_form_recipients r ON r.form_id=f.id
WHERE f.tenant_id=sqlc.arg(tenant)::text::uuid AND f.app_id=sqlc.arg(app)::text::uuid
 AND f.id=sqlc.arg(form_id)::text::uuid AND r.id=sqlc.arg(recipient)::text::uuid AND r.access_token=sqlc.arg(link)::text
 AND f.status='waiting' AND f.expiration_time>clock_timestamp() AND f.submitted_at IS NULL
FOR SHARE OF f,r;

-- name: ResolveFormUpload :one
SELECT g.id::text AS grant_id,f.id::text AS form_id,f.tenant_id::text AS tenant,f.app_id::text AS app,
 r.id::text AS recipient,w.created_by::text AS actor,replace(w.created_by_role,'_','-')::text AS actor_role,
 f.created_at,f.expiration_time,f.status
FROM human_input_form_upload_tokens g
JOIN human_input_forms f ON f.id=g.form_id AND f.tenant_id=g.tenant_id AND f.app_id=g.app_id
JOIN human_input_form_recipients r ON r.form_id=f.id AND r.id=g.recipient_id
JOIN workflow_runs w ON w.id=f.workflow_run_id AND w.tenant_id=f.tenant_id AND w.app_id=f.app_id
JOIN apps a ON a.id=f.app_id AND a.tenant_id=f.tenant_id
JOIN tenants t ON t.id=f.tenant_id
WHERE g.token=sqlc.arg(token_)::text AND t.status<>'archive'
 AND r.recipient_type IN ('standalone_web_app','email_member','email_external','backstage')
 AND ((replace(w.created_by_role,'_','-')='end-user' AND EXISTS(
   SELECT 1 FROM end_users e WHERE e.id=w.created_by AND e.app_id=f.app_id AND e.tenant_id=f.tenant_id))
 OR (w.created_by_role='account' AND EXISTS (
   SELECT 1 FROM tenant_account_joins j JOIN accounts u ON u.id=j.account_id
   WHERE j.tenant_id=f.tenant_id AND u.id=w.created_by AND u.status='active')))
FOR SHARE OF f,g,r,w;

-- name: LinkFormUpload :execrows
INSERT INTO human_input_form_upload_files(id,tenant_id,app_id,form_id,upload_file_id,upload_token_id)
SELECT sqlc.arg(id)::text::uuid,f.tenant_id,f.app_id,f.id,u.id,g.id
FROM human_input_forms f JOIN human_input_form_upload_tokens g ON g.form_id=f.id AND g.tenant_id=f.tenant_id AND g.app_id=f.app_id
JOIN upload_files u ON u.tenant_id=f.tenant_id
WHERE g.id=sqlc.arg(grant_id)::text::uuid AND f.id=sqlc.arg(form_id)::text::uuid
 AND f.tenant_id=sqlc.arg(tenant)::text::uuid AND f.app_id=sqlc.arg(app)::text::uuid
 AND f.status='waiting' AND f.expiration_time>clock_timestamp() AND f.submitted_at IS NULL
 AND u.id=sqlc.arg(upload_id)::text::uuid AND u.created_by=sqlc.arg(actor)::text::uuid
 AND replace(u.created_by_role,'_','-')=sqlc.arg(actor_role)::text
FOR SHARE OF u;

-- name: FormFileOwner :one
SELECT u.created_by::text AS actor,replace(u.created_by_role,'_','-')::text AS actor_role,coalesce(u.source_url,'')::text AS source_url
FROM human_input_form_upload_files l
JOIN human_input_form_upload_tokens g ON g.id=l.upload_token_id AND g.form_id=l.form_id AND g.tenant_id=l.tenant_id AND g.app_id=l.app_id
JOIN upload_files u ON u.id=l.upload_file_id AND u.tenant_id=l.tenant_id
WHERE l.tenant_id=sqlc.arg(tenant)::text::uuid AND l.app_id=sqlc.arg(app)::text::uuid
 AND l.form_id=sqlc.arg(form_id)::text::uuid AND g.recipient_id=sqlc.arg(recipient)::text::uuid
 AND l.upload_file_id=sqlc.arg(upload_id)::text::uuid;
