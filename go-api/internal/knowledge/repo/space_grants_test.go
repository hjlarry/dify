package repo_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func grantSigner(t *testing.T) *crypto.RS256Signer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := crypto.NewRS256Signer("test", pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), "")
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func TestKnowledgeSpaceGrantFence(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.Open(t)
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, pool, query, args...) }
	tenant, account, app, space, remote := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO tenants(id,name) VALUES($1,'tenant')`, tenant)
	exec(`INSERT INTO accounts(id,name,email,status) VALUES($1,'owner','owner@example.org','active')`, account)
	exec(`INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')`, tenant, account)
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'Assistant','agent',true,true)`, app, tenant)
	exec(`INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,state)
 VALUES ($1,$2,$3,'seed',$4,'active')`, space, tenant, account, remote)
	exec(`INSERT INTO knowledge_fs_authorization_revisions(id,tenant_id,control_space_id,membership_epoch,space_acl_epoch,external_access_epoch,content_policy_revision,revoke_sequence)
 VALUES (gen_random_uuid(),$1,$2,3,5,7,2,0)`, tenant, space)
	exec(`INSERT INTO app_knowledge_fs_space_joins(id,tenant_id,control_space_id,app_id,join_type,status) VALUES(gen_random_uuid(),$1,$2,$3,'agent','active')`, tenant, space, app)
	exec(`INSERT INTO knowledge_fs_external_access_policies(id,tenant_id,control_space_id,agent_enabled,workflow_enabled) VALUES(gen_random_uuid(),$1,$2,true,false)`, tenant, space)
	signer := grantSigner(t)
	var err error
	store := &repo.Store{Pool: pool}
	issuer := usecase.SpaceIssuer{Store: store, Key: signer, Issuer: "dify-control-plane", Audience: "knowledge-fs", TTL: 30, Preview: func(context.Context, domain.SpaceAccess, bool) (bool, error) { return true, nil }}
	a := domain.SpaceAccess{SpacePrincipal: domain.SpacePrincipal{Caller: domain.Caller{Tenant: tenant, App: app, User: account, Role: "account"}, Channel: "agent"}, Control: space, Operation: "retrieveEvidence"}
	check := func(allowed bool) domain.SpaceGrant {
		t.Helper()
		grant, err := issuer.Issue(ctx, a)
		if allowed && (err != nil || grant.Space != remote || grant.Token == "") || !allowed && (err == nil || grant.Token != "") {
			t.Fatal("incorrect issuance", allowed, err)
		}
		return grant
	}
	check(false)
	exec(`INSERT INTO knowledge_fs_workspace_cutover_ledgers(id,tenant_id,phase,freeze_at,cutover_at,product_routes_enabled,capability_v2_enabled,integrated_mode_enabled,legacy_acl_read_only,source_revision_watermark,applied_revision_watermark)
 VALUES (gen_random_uuid(),$1,'observing',now(),now(),true,true,true,true,'{}','{}')`, tenant)
	first := check(true)
	exec(`ALTER TABLE knowledge_fs_capability_issuance_audits ADD CONSTRAINT force_error CHECK(false) NOT VALID`)
	check(false)
	exec(`ALTER TABLE knowledge_fs_capability_issuance_audits DROP CONSTRAINT force_error`)
	var recorded, audited int
	if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM knowledge_fs_capability_issuance_reservations),
 (SELECT count(*) FROM knowledge_fs_capability_issuance_audits WHERE length(jti_hash)=71 AND claims_summary->>'action'='queries.retrieval_test')`).Scan(&recorded, &audited); err != nil || recorded != 1 || audited != 1 {
		t.Fatal(recorded, audited, err)
	}
	t.Run("workflow miss reauthorization", func(t *testing.T) {
		appID := uuid.NewString()
		exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'Lookup','workflow',true,true)`, appID, tenant)
		exec(`INSERT INTO app_knowledge_fs_space_joins(id,tenant_id,control_space_id,app_id,join_type,status) VALUES(gen_random_uuid(),$1,$2,$3,'workflow','active')`, tenant, space, appID)
		access := a
		access.Operation = domain.WorkflowMissOperation
		if _, err := issuer.Issue(ctx, access); err == nil {
			t.Fatal("issued to agent")
		}
		access.Channel, access.App = "workflow", appID
		if _, err := issuer.Issue(ctx, access); err == nil {
			t.Fatal("workflow access off")
		}
		exec(`UPDATE knowledge_fs_external_access_policies SET workflow_enabled=true WHERE tenant_id=$1`, tenant)
		var last string
		for range 2 {
			v, err := issuer.Issue(ctx, access)
			if err != nil || v.Trace == last || v.Space != remote {
				t.Fatal("grant", err)
			}
			var action string
			if err = pool.QueryRow(ctx, `SELECT claims_summary->>'action' FROM knowledge_fs_capability_issuance_audits WHERE trace_id=$1`, v.Trace).Scan(&action); err != nil || action != "queries.failed_retrieval.capture" {
				t.Fatal(action, err)
			}
			last = v.Trace
		}
		exec(`DELETE FROM app_knowledge_fs_space_joins WHERE app_id=$1`, appID)
		if _, err := issuer.Issue(ctx, access); err == nil {
			t.Fatal("binding revoked")
		}
		exec(`UPDATE knowledge_fs_external_access_policies SET workflow_enabled=false WHERE tenant_id=$1`, tenant)
	})
	// A second connection cannot acquire the revocation lock during signing.
	_, err = store.IssueSpace(ctx, a, func(rev domain.SpaceRevision) (domain.SpaceIssuance, error) {
		if rev.Membership != 3 || rev.ACL != 5 || rev.External != 7 {
			t.Error("wrong revision")
		}
		var id string
		e := pool.QueryRow(ctx, `SELECT id::text FROM knowledge_fs_authorization_revisions WHERE tenant_id=$1 FOR UPDATE NOWAIT`, tenant).Scan(&id)
		var pg *pgconn.PgError
		if !errors.As(e, &pg) || pg.Code != "55P03" {
			t.Error("unfenced revision", e)
		}
		return domain.SpaceIssuance{}, domain.ErrSpaceDisabled
	})
	if err == nil {
		t.Fatal("failed signer")
	}
	exec(`UPDATE knowledge_fs_authorization_revisions SET space_acl_epoch=6 WHERE tenant_id=$1`, tenant)
	if check(true).Fingerprint == first.Fingerprint {
		t.Fatal("stale fingerprint")
	}
	job := uuid.NewString()
	exec(`INSERT INTO knowledge_fs_upgrade_jobs(id,tenant_id,new_control_space_id,old_dataset_id,requested_by_account_id,owner_account_id,
 idempotency_key,snapshot_at,config_snapshot,permission_snapshot,app_binding_snapshot,tag_ids_snapshot)
 VALUES($1,$2,$3,gen_random_uuid(),$4,$4,'upgrade',now(),'{}','{}','[]','[]')`, job, tenant, space, account)
	exec(`INSERT INTO knowledge_fs_upgrade_documents(id,job_id,tenant_id,desired_enabled,old_document_id,name,data_source_type,
 data_source_info,legacy_indexing_status,legacy_archived,metadata_snapshot)
 VALUES(gen_random_uuid(),$1,$2,false,gen_random_uuid(),'notes','upload_file','{}','completed',false,'{}')`, job, tenant)
	check(false)
	a.Operation = "statKnowledgeFs"
	check(true)
	a.Operation = "retrieveEvidence"
	exec(`UPDATE knowledge_fs_upgrade_jobs SET status='succeeded',stage='completed' WHERE id=$1`, job)
	exec(`UPDATE knowledge_fs_upgrade_documents SET status='succeeded' WHERE job_id=$1`, job)
	claim := func() *domain.UpgradeReconciliation {
		t.Helper()
		work, e := store.ClaimUpgradeReconciliation(ctx)
		if e != nil {
			t.Fatal(e)
		}
		return work
	}
	firstClaim := claim()
	if firstClaim == nil || len(firstClaim.Documents) != 1 || claim() != nil {
		t.Fatal("reconciliation claim")
	}
	progress := domain.UpgradeProgress{Item: firstClaim.Documents[0].ID, Logical: uuid.NewString()}
	if err = store.RecordUpgradeDocument(ctx, firstClaim, progress); err != nil {
		t.Fatal(err)
	}
	check(false)
	expire := func() {
		exec(`UPDATE knowledge_fs_upgrade_jobs SET reconciliation_lease_expires_at=now()-interval '1 second' WHERE id=$1`, job)
	}
	expire()
	next := claim()
	if next == nil || next.Documents[0].Logical != progress.Logical || next.Documents[0].Applied {
		t.Fatal(next)
	}
	progress.Available = true
	if err = store.RecordUpgradeDocument(ctx, firstClaim, progress); !errors.Is(err, domain.ErrLifecycleLease) {
		t.Fatal(err)
	}
	check(false)
	if err = store.RecordUpgradeDocument(ctx, next, progress); err != nil {
		t.Fatal(err)
	}
	check(true)
	progress.Available, progress.Failure = false, "metadata pending"
	if err = store.RecordUpgradeDocument(ctx, next, progress); err != nil {
		t.Fatal(err)
	}
	if err = store.ReleaseUpgradeReconciliation(ctx, next); err != nil {
		t.Fatal(err)
	}
	if claim() != nil {
		t.Fatal("ignored retry backoff")
	}
	expire()
	final := claim()
	if final == nil || !final.Documents[0].Applied {
		t.Fatal(final)
	}
	progress.Failure, progress.Finished = "", true
	if err = store.RecordUpgradeDocument(ctx, final, progress); err != nil {
		t.Fatal(err)
	}
	if err = store.ReleaseUpgradeReconciliation(ctx, final); err != nil {
		t.Fatal(err)
	}
	expire()
	if claim() != nil {
		t.Fatal("repeated successful reconciliation")
	}
	var count int
	if err = pool.QueryRow(ctx, `SELECT state_reconcile_attempt_count FROM knowledge_fs_upgrade_documents WHERE job_id=$1
 AND state_reconciled_at IS NOT NULL AND state_reconcile_error IS NULL`, job).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	check(true)
	exec(`UPDATE knowledge_fs_external_access_policies SET agent_enabled=false WHERE tenant_id=$1`, tenant)
	check(false)
	a.Channel = "interactive"
	check(true)
	exec(`UPDATE knowledge_fs_control_spaces SET owner_account_id=$1 WHERE id=$2`, uuid.NewString(), space)
	check(false)
	exec(`INSERT INTO knowledge_fs_control_space_permissions(id,tenant_id,control_space_id,account_id,role,status) VALUES(gen_random_uuid(),$1,$2,$3,'viewer','active')`, tenant, space, account)
	check(false)
	exec(`UPDATE knowledge_fs_control_spaces SET visibility='partial_members' WHERE id=$1`, space)
	check(true)
	// Workspace CLI reads have no app or MCP selection. Both switches
	// must still hold when the capability is issued.
	a.OpenFiles = true
	check(false)
	a.App = ""
	for _, op := range []string{"listKnowledgeFs", "treeKnowledgeFs", "grepKnowledgeFs", "findKnowledgeFs", "diffKnowledgeFs", "statKnowledgeFs", "catKnowledgeFs"} {
		a.Operation = op
		check(true)
	}
	a.Operation = "retrieveEvidence"
	check(false)
	a.Operation = "openNodeKnowledgeFs"
	check(false)
	a.Operation = "listKnowledgeFs"
	exec(`UPDATE knowledge_fs_external_access_policies SET personal_agent_enabled=false WHERE tenant_id=$1`, tenant)
	check(false)
	exec(`UPDATE knowledge_fs_external_access_policies SET personal_agent_enabled=true WHERE tenant_id=$1`, tenant)
	exec(`INSERT INTO knowledge_agent_workspace_settings(tenant_id,enabled) VALUES($1,false)`, tenant)
	check(false)
	exec(`DELETE FROM knowledge_agent_workspace_settings WHERE tenant_id=$1`, tenant)
	check(true)
	a.App = app
	a.OpenFiles = false
	a.Operation = "retrieveEvidence"
	// Personal MCP grants are restricted to an account-only principal.
	a.Connection = uuid.NewString()
	check(false)
	a.App = ""
	check(false)
	exec(`INSERT INTO oauth_grants(id,account_id,tenant_id,kind,name,resource,scope) VALUES($1,$2,$3,'personal','client','/openapi/v1/mcp/knowledge','knowledge:read')`, a.Connection, account, tenant)
	check(false)
	exec(`INSERT INTO knowledge_agent_grant_spaces(grant_id,control_space_id,tenant_id) VALUES($1,$2,$3)`, a.Connection, space, tenant)
	check(true)
	a.Operation = "getLogicalDocument"
	check(false)
	a.Resource = "doc-1"
	check(true)
	a.Operation = "captureAgentKnowledgeInvestigation"
	a.Resource = ""
	check(false)
	a.Operation = "listLogicalDocuments"
	check(true)
	exec(`UPDATE knowledge_fs_external_access_policies SET personal_agent_enabled=false WHERE tenant_id=$1`, tenant)
	check(false)
	exec(`UPDATE knowledge_fs_external_access_policies SET personal_agent_enabled=true WHERE tenant_id=$1`, tenant)
	exec(`INSERT INTO knowledge_agent_workspace_settings(tenant_id,enabled) VALUES($1,false)`, tenant)
	check(false)
	exec(`UPDATE knowledge_agent_workspace_settings SET enabled=true WHERE tenant_id=$1`, tenant)
	check(true)
	// A single missing selection or disabled base rejects a whole batch.
	b := a
	other, otherRemote := uuid.NewString(), uuid.NewString()
	b.Batch = []string{space, other}
	slices.Sort(b.Batch)
	b.Operation, b.Control = "batchSpaceSummaries", b.Batch[0]
	exec(`INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,state)
 VALUES ($1,$2,$3,'batch',$4,'active')`, other, tenant, account, otherRemote)
	exec(`INSERT INTO knowledge_fs_authorization_revisions(id,tenant_id,control_space_id,membership_epoch,space_acl_epoch,external_access_epoch,content_policy_revision,revoke_sequence)
 VALUES (gen_random_uuid(),$1,$2,9,2,3,5,0)`, tenant, other)
	refused := func() {
		t.Helper()
		if grant, err := issuer.Issue(ctx, b); err == nil || grant.Token != "" {
			t.Fatal("unavailable selection was issued")
		}
	}
	refused()
	exec(`INSERT INTO knowledge_agent_grant_spaces(grant_id,control_space_id,tenant_id) VALUES($1,$2,$3)`, a.Connection, other, tenant)
	batch, err := issuer.Issue(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{remote, otherRemote}
	if b.Control == other {
		slices.Reverse(want)
	}
	if !slices.Equal(batch.Spaces, want) {
		t.Fatal("batch binding order")
	}
	content, err := base64.RawURLEncoding.DecodeString(strings.Split(batch.Token, ".")[1])
	var claims struct {
		Action   string
		Resource struct{ ID, Type string }
		Scope    []string       `json:"content_scope_ids"`
		Policy   int            `json:"content_policy_revision"`
		Rev      map[string]int `json:"authz_revision"`
	}
	if err != nil || json.Unmarshal(content, &claims) != nil || claims.Action != "knowledge_spaces.status.batch" || claims.Resource.Type != "namespace" || claims.Resource.ID != tenant || !slices.Equal(claims.Scope, want) || claims.Policy != 5 || claims.Rev["membership_epoch"] != 9 || claims.Rev["space_acl_epoch"] != 6 || claims.Rev["external_access_epoch"] != 7 {
		t.Error("incorrect namespace claims", claims)
	}
	exec(`INSERT INTO knowledge_fs_external_access_policies(tenant_id,control_space_id,personal_agent_enabled) VALUES($1,$2,false)`, tenant, other)
	refused()
	b.Batch = []string{b.Control, b.Control}
	refused()
	// Console permissions are independent of personal-agent switches. Keep
	// the catalog order even when the DB locks in the opposite order.
	b.Batch = []string{space, other}
	b.SummarySpaces = []string{remote, otherRemote}
	if space < other {
		slices.Reverse(b.Batch)
		slices.Reverse(b.SummarySpaces)
	}
	b.Control = b.Batch[0]
	refused()
	b.Connection = ""
	summary, err := issuer.Issue(ctx, b)
	if err != nil || !slices.Equal(summary.Spaces, b.SummarySpaces) {
		t.Fatal("console batch", err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(strings.Split(summary.Token, ".")[1])
	digest := sha256.Sum256([]byte(strings.Join(append(slices.Clone(b.Batch), b.SummarySpaces...), "\x00")))
	var header domain.Object
	if json.Unmarshal(raw, &header) != nil || header["grant_id"] != "account:"+account+":batch:"+hex.EncodeToString(digest[:12]) {
		t.Fatal("wrong catalog grant")
	}
	b.SummarySpaces[1] = uuid.NewString()
	refused()
	b.SummarySpaces[1] = b.SummarySpaces[0]
	refused()
	b.SummarySpaces = summary.Spaces
	b.Batch[0] = b.Batch[1]
	b.Control = b.Batch[0]
	refused()
	exec(`UPDATE oauth_grants SET revoked_at=now() WHERE id=$1`, a.Connection)
	check(false)
	a.Connection, a.App, a.Operation = "", app, "retrieveEvidence"
	exec(`UPDATE knowledge_fs_workspace_cutover_ledgers SET rolled_back_at=now() WHERE tenant_id=$1`, tenant)
	check(false)
}

func TestSpaceLifecycleAudit(t *testing.T) {
	s, a, _ := spaceAdmin(t)
	ctx := t.Context()
	scope := domain.LifecycleScope{Tenant: a.Tenant, Control: a.Control, Operation: domain.ListRemoteSpaces, Trace: uuid.NewString()}
	audit := func(want bool) {
		t.Helper()
		err := s.AuditLifecycle(ctx, scope, uuid.NewString(), []byte(`{}`))
		if want != (err == nil) || !want && !errors.Is(err, domain.ErrSpaceDenied) {
			t.Fatal("unexpected lifecycle audit", err)
		}
	}
	audit(true)
	scope.Tenant = uuid.NewString()
	audit(false)
	scope.Tenant, scope.Remote, scope.Operation = a.Tenant, uuid.NewString(), domain.DeleteRemoteSpace
	audit(false)
	if err := s.Pool.QueryRow(ctx, `SELECT knowledge_space_id::text FROM knowledge_fs_control_spaces WHERE id=$1`, scope.Control).Scan(&scope.Remote); err != nil {
		t.Fatal(err)
	}
	audit(true)
}

func TestProductGrantFence(t *testing.T) {
	ctx := t.Context()
	store, a, member := spaceAdmin(t)
	issuer := usecase.SpaceIssuer{Store: store, Key: grantSigner(t), Issuer: "dify-control-plane", Audience: "knowledge-fs", TTL: 30}
	x := domain.SpaceAccess{Product: true, SpacePrincipal: domain.SpacePrincipal{Caller: domain.Caller{Tenant: a.Tenant, User: a.Account, Role: "account"}, Channel: "interactive"}, Control: a.Control, Operation: "getSource", Resource: "source-123", Permissions: a.Permissions}
	check := func(access domain.SpaceAccess, want error) domain.SpaceGrant {
		t.Helper()
		g, err := issuer.Issue(ctx, access)
		if !errors.Is(err, want) || (want == nil) != g.ValidFor(access) || (want != nil && g.Token != "") {
			t.Fatalf("grant %s %s, got %v, want %v", access.Channel, access.Operation, err, want)
		}
		return g
	}
	g := check(x, nil)
	claims := func(g domain.SpaceGrant) domain.Object {
		t.Helper()
		data, err := base64.RawURLEncoding.DecodeString(strings.Split(g.Token, ".")[1])
		var payload domain.Object
		if err != nil || json.Unmarshal(data, &payload) != nil {
			t.Fatal("bad claims")
		}
		return payload
	}
	r := claims(g)["resource"].(map[string]any)
	if r["type"] != "source" || r["parent_id"] != g.Space || r["id"] != x.Resource {
		t.Fatal(r)
	}
	view := x
	view.User = member
	check(view, domain.ErrProductSpace)
	if _, err := store.SpaceMembers(ctx, a, []domain.SpaceMember{{Account: member, Role: "viewer"}}); err != nil {
		t.Fatal(err)
	}
	check(view, domain.ErrProductSpace)
	pgtest.Exec(t, store.Pool, `UPDATE knowledge_fs_control_spaces SET visibility='partial_members' WHERE id=$1`, a.Control)
	check(view, nil)
	view.Operation = "deleteSource"
	check(view, domain.ErrProductAccess)
	view.User = a.Account
	view.Permissions = nil
	check(view, domain.ErrProductSpace)
	ns := x
	ns.Operation, ns.Control, ns.Resource = "listSourceProviders", "namespace:"+a.Tenant, ""
	if n := check(ns, nil); claims(n)["resource"].(map[string]any)["id"] != a.Tenant {
		t.Fatal("wrong namespace")
	}
	ns.Operation = "listSources"
	check(ns, domain.ErrSpaceDenied)
	scope := domain.Scope{Tenant: a.Tenant, Account: a.Account, Role: "owner"}
	key, err := store.CreateKey(ctx, scope, domain.KeyBindings{Spaces: []string{a.Control}})
	if err != nil {
		t.Fatal(err)
	}
	svc := x
	svc.Channel, svc.Role, svc.User, svc.Permissions = "service", "dataset", key.ID, nil
	check(svc, domain.ErrProductAccess)
	if _, err = store.SpacePolicy(ctx, a, &domain.SpaceExternalChange{SpaceChannels: domain.SpaceChannels{Service: true}}); err != nil {
		t.Fatal(err)
	}
	if c := claims(check(svc, nil)); c["sub"] != "dify-dataset-api-key:"+key.ID || c["azp"] != "dify-service-api" || c["caller_kind"] != "service" {
		t.Fatal("wrong service subject")
	}
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, store.Pool, q, args...) }
	other := uuid.NewString()
	exec(`INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,state) VALUES($1,$2,$3,'second',gen_random_uuid(),'active')`, other, a.Tenant, a.Account)
	exec(`UPDATE dataset_api_token_bindings SET control_space_id=$2 WHERE api_token_id=$1`, key.ID, other)
	check(svc, domain.ErrProductAccess)
	exec(`UPDATE dataset_api_token_bindings SET control_space_id=$1 WHERE api_token_id=$2`, a.Control, key.ID)
	tx, err := store.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SELECT id FROM tenants WHERE id=$1 FOR UPDATE`, a.Tenant); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { _, err := issuer.Issue(ctx, svc); finished <- err }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var blocked bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid)))`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("issuer did not wait on tenant lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err = tx.Exec(ctx, `UPDATE knowledge_fs_external_access_policies SET service_api_enabled=false WHERE control_space_id=$1`, a.Control); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-finished; !errors.Is(err, domain.ErrProductAccess) {
		t.Fatal(err)
	}
	var count int
	if err = store.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM knowledge_fs_capability_issuance_audits WHERE claims_summary->>'caller_kind'='service'`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestProductServiceProfile(t *testing.T) {
	ctx := t.Context()
	s, a, _ := spaceAdmin(t)
	scope := domain.Scope{Tenant: a.Tenant, Account: a.Account, Role: "owner"}
	key, err := s.CreateKey(ctx, scope, domain.KeyBindings{})
	if err != nil {
		t.Fatal(err)
	}
	for token, want := range map[string]error{"": identity.ErrNoBearer, "not-issued": identity.ErrInvalidKey, "sk-resource": identity.ErrInvalidKey} {
		if _, err = s.ProductCredential(ctx, token); !errors.Is(err, want) {
			t.Fatal(err)
		}
	}
	caller, err := s.ProductCredential(ctx, key.Token)
	if err != nil || caller.Role != "dataset" || caller.User != key.ID || caller.Tenant != a.Tenant {
		t.Fatal(caller, err)
	}
	check := func(id string, want error) {
		t.Helper()
		remote, err := s.ProductSpace(ctx, caller, id)
		if !errors.Is(err, want) || (remote != "") != (want == nil) {
			t.Fatal(remote, err, want)
		}
	}
	check("bad", domain.ErrProductCredential)
	check(uuid.NewString(), domain.ErrProductCredential)
	check(a.Control, domain.ErrProductAccess)
	if _, err = s.SpacePolicy(ctx, a, &domain.SpaceExternalChange{SpaceChannels: domain.SpaceChannels{Service: true}}); err != nil {
		t.Fatal(err)
	}
	check(a.Control, nil)
	exec := func(query string, params ...any) { t.Helper(); pgtest.Exec(t, s.Pool, query, params...) }
	dataset := uuid.NewString()
	exec("INSERT INTO datasets(id,tenant_id,name,created_by) VALUES($1,$2,'A',$3)", dataset, a.Tenant, a.Account)
	legacy, err := s.CreateKey(ctx, scope, domain.KeyBindings{Datasets: []string{dataset}})
	if err != nil {
		t.Fatal(err)
	}
	caller, err = s.ProductCredential(ctx, legacy.Token)
	if err != nil {
		t.Fatal(err)
	}
	check(a.Control, domain.ErrProductAccess)
	bound, err := s.CreateKey(ctx, scope, domain.KeyBindings{Spaces: []string{a.Control}})
	if err != nil {
		t.Fatal(err)
	}
	caller, err = s.ProductCredential(ctx, bound.Token)
	if err != nil {
		t.Fatal(err)
	}
	check(a.Control, nil)
	exec(`UPDATE knowledge_fs_control_spaces SET state='deleting' WHERE id=$1`, a.Control)
	check(a.Control, domain.ErrProductAccess)
	exec(`DELETE FROM knowledge_fs_authorization_revisions WHERE control_space_id=$1`, a.Control)
	check(a.Control, domain.ErrProductCredential)
	exec(`DELETE FROM api_tokens WHERE id=$1`, bound.ID)
	if _, err = s.ProductCredential(ctx, bound.Token); !errors.Is(err, identity.ErrInvalidKey) {
		t.Fatal(err)
	}
}
func TestSpaceUploadRenewal(t *testing.T) {
	ctx := t.Context()
	s, a, _ := spaceAdmin(t)
	issuer := usecase.SpaceIssuer{Store: s, Key: grantSigner(t), Issuer: "dify-control-plane", Audience: "knowledge-fs", TTL: 10}
	request := domain.SpaceAccess{Product: true, SpacePrincipal: domain.SpacePrincipal{Caller: domain.Caller{Tenant: a.Tenant, User: a.Account, Role: "account"}, Channel: "interactive"}, Control: a.Control, Operation: "uploadSmallFile", Resource: "session", Permissions: a.Permissions}
	first, err := issuer.Issue(ctx, request)
	if err != nil || first.ExpiresAt.IsZero() {
		t.Fatal(err)
	}
	request.RenewTrace = first.Trace
	issuer.TTL = 60
	next, err := issuer.Issue(ctx, request)
	if err != nil || first.Trace != next.Trace || first.Token == next.Token || !next.ExpiresAt.After(first.ExpiresAt) {
		t.Fatalf("renewal %v", err)
	}
	reject := func(changed domain.SpaceAccess) {
		t.Helper()
		if result, err := issuer.Issue(ctx, changed); !errors.Is(err, domain.ErrSpaceDenied) || result.Token != "" {
			t.Fatalf("reused reservation: %v", err)
		}
	}
	changed := request
	changed.Resource = "other"
	reject(changed)
	changed = request
	changed.RenewTrace = uuid.NewString()
	reject(changed)
	changed = request
	changed.Operation = "getSource"
	reject(changed)
	pgtest.Exec(t, s.Pool, `UPDATE knowledge_fs_authorization_revisions SET space_acl_epoch=space_acl_epoch+1 WHERE control_space_id=$1`, a.Control)
	reject(request)
	var version, count int
	if err = s.Pool.QueryRow(ctx, `SELECT row_version,(SELECT count(*) FROM knowledge_fs_capability_issuance_audits WHERE trace_id=$1) FROM knowledge_fs_capability_issuance_reservations WHERE trace_id=$1`, first.Trace).Scan(&version, &count); err != nil || version != 2 || count != 2 {
		t.Fatal(version, count, err)
	}
}

func TestSpaceIssuanceRollback(t *testing.T) {
	ctx := t.Context()
	s, a, _ := spaceAdmin(t)
	issuer := usecase.SpaceIssuer{Store: s, Key: grantSigner(t), Issuer: "dify-control-plane", Audience: "knowledge-fs", TTL: 30}
	r := domain.SpaceAccess{Product: true, SpacePrincipal: domain.SpacePrincipal{Caller: domain.Caller{Tenant: a.Tenant, User: a.Account, Role: "account"}, Channel: "interactive"}, Control: a.Control, Operation: "uploadSmallFile", Resource: "session", Permissions: a.Permissions}
	if _, err := s.IssueSpace(ctx, r, nil); !errors.Is(err, domain.ErrSpaceDisabled) {
		t.Fatal(err)
	}
	if _, err := s.IssueSpace(ctx, r, func(domain.SpaceRevision) (domain.SpaceIssuance, error) {
		return domain.SpaceIssuance{Grant: domain.SpaceGrant{Space: "foreign", Token: "discard"}}, nil
	}); !errors.Is(err, domain.ErrSpaceDenied) {
		t.Fatal(err)
	}
	assertRows := func(version, count int) {
		t.Helper()
		var v, n int
		err := s.Pool.QueryRow(ctx, `SELECT coalesce(sum(row_version),0),(SELECT count(*) FROM knowledge_fs_capability_issuance_audits)
   FROM knowledge_fs_capability_issuance_reservations`).Scan(&v, &n)
		if err != nil || v != version || n != count {
			t.Fatal(err, v, n)
		}
	}
	fail := func(table string) {
		t.Helper()
		pgtest.Exec(t, s.Pool, "ALTER TABLE "+table+" ADD CONSTRAINT deny_issue CHECK (false) NOT VALID")
		grant, err := issuer.Issue(ctx, r)
		pgtest.Exec(t, s.Pool, "ALTER TABLE "+table+" DROP CONSTRAINT deny_issue")
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "23514" || grant.Token != "" {
			t.Fatalf("expected rejected write to %s: %v", table, err)
		}
	}
	for _, table := range []string{"knowledge_fs_capability_issuance_reservations", "knowledge_fs_capability_issuance_audits"} {
		fail(table)
		assertRows(0, 0)
	}
	first, err := issuer.Issue(ctx, r)
	if err != nil || first.Token == "" {
		t.Fatal(err)
	}
	assertRows(1, 1)
	r.RenewTrace = first.Trace
	for _, table := range []string{"knowledge_fs_capability_issuance_reservations", "knowledge_fs_capability_issuance_audits"} {
		fail(table)
		assertRows(1, 1)
	}
	if grant, err := issuer.Issue(ctx, r); err != nil || grant.Trace != first.Trace {
		t.Fatal(err)
	}
	assertRows(2, 2)
}
