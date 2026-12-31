package acceptance_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAccountBackfillCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	pgtest.Exec(t, db, `INSERT INTO accounts(name,email,status) VALUES('A','a.b+one@googlemail.com','active'),('B','ab@gmail.com','banned')`)
	const command = "backfill-account-normalized-email"
	for _, tc := range []struct {
		apply           bool
		changed, groups string
	}{{false, "2", "0"}, {true, "2", "1"}, {true, "0", "1"}} {
		args := []string{command, "--batch-size", "1"}
		if tc.apply {
			args = append(args, "--apply")
		}
		out := d.run("worker", args...)
		if !strings.Contains(out, `"changed":`+tc.changed) || !strings.Contains(out, `"duplicate_groups":`+tc.groups) || tc.apply && !strings.Contains(out, `"status":"banned"`) {
			t.Fatal(out)
		}
	}
}

func (d *deployment) operatorCommand(success bool, input string, args ...string) string {
	d.T.Helper()
	cmd := exec.CommandContext(d.T.Context(), filepath.Join(d.dir, "worker"), args...)
	cmd.Dir, cmd.Env, cmd.Stdin = d.dir, d.env, strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	if (err == nil) != success {
		d.T.Fatalf("unexpected %s result: %v", args[0], err)
	}
	return string(out)
}

func TestAccountResetCommand(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "REDIS_KEY_PREFIX=test", "PASSWORD_PEPPER=operator")
	pgtest.Exec(t, db, `INSERT INTO accounts(name,email,normalized_email,status,created_at) VALUES
 ('Old','a.b+first@gmail.com','ab@gmail.com','active','2021-01-01'),
 ('Other','ab@gmail.com','ab@gmail.com','active','2022-01-01'),
 ('Mixed','Mixed@example.org','mixed@example.org','banned','2022-01-01')`)
	pgtest.Exec(t, db, `INSERT INTO account_integrates(account_id,provider,open_id,encrypted_token) SELECT id,'github','example','' FROM accounts WHERE name='Mixed'`)
	const key = "test:login_error_rate_limit:ab@gmail.com"
	if err := d.cache.Set(key, "8"); err != nil {
		t.Fatal(err)
	}
	secret := uuid.NewString() + "a7"
	for _, tc := range []struct {
		confirm string
		ok      bool
	}{{"mismatch", false}, {secret, true}} {
		out := d.operatorCommand(tc.ok, secret+"\n"+tc.confirm+"\n", "reset-password", "--email", "ab@gmail.com")
		if strings.Contains(out, secret) || d.cache.Exists(key) == tc.ok {
			t.Fatal("password output or failure counter mismatch")
		}
	}
	var hash, salt string
	if err := db.QueryRow(ctx, `SELECT password,password_salt FROM accounts WHERE name='Other'`).Scan(&hash, &salt); err != nil {
		t.Fatal(err)
	}
	if ok, err := crypto.VerifyPassword(secret, hash, salt, "operator"); !ok || err != nil {
		t.Fatal("reset password not usable")
	}
	d.operatorCommand(false, "short\nshort\n", "reset-password", "--email", "ab@gmail.com")
	d.operatorCommand(false, secret+"\n"+secret+"\n", "reset-password", "--email", "absent@example.org")
	for _, bad := range []string{"bad..value@example.org", "bad@x", "a.b+new@googlemail.com"} {
		d.operatorCommand(false, "", "reset-email", "--email", "mixed@example.org", "--new-email", bad, "--email-confirm", bad)
	}
	d.operatorCommand(false, "mixed@example.org\nNew@ME.com\nwrong\n", "reset-email")
	d.operatorCommand(true, "mixed@example.org\nNew@ME.com\nNew@ME.com\n", "reset-email")
	var valid bool
	if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM accounts a JOIN account_integrates i ON i.account_id=a.id
 WHERE a.email='new@me.com' AND a.normalized_email='new@icloud.com' AND a.status='banned')
 AND EXISTS(SELECT 1 FROM accounts WHERE name='Old' AND password IS NULL)`).Scan(&valid); err != nil || !valid {
		t.Fatal(valid, err)
	}
	pgtest.Exec(t, db, `INSERT INTO accounts(name,email,status) VALUES('Duplicate','ab@gmail.com','active')`)
	d.operatorCommand(false, secret+"\n"+secret+"\n", "reset-password", "--email", "ab@gmail.com")
}

func TestAccountCreateTenantCommand(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	args := []string{"create-tenant", "--email", "  A.B+signup@Googlemail.com ", "--name", " 研发团队 ", "--language", "zh-Hans"}
	// A denied workspace must not strand a new local account.
	d.env = append(d.env, "ALLOW_CREATE_WORKSPACE=false")
	if out := d.operatorCommand(false, "", args...); strings.Contains(out, "Password:") {
		t.Fatal("secret returned on denied registration")
	}
	d.env = append(d.env, "ALLOW_CREATE_WORKSPACE=true", "ALLOW_REGISTER=false")
	d.operatorCommand(false, "", args...)
	d.env = append(d.env, "ALLOW_REGISTER=true")
	out := d.operatorCommand(true, "", args...)
	const email = "a.b+signup@googlemail.com"
	prefix, secret, ok := strings.Cut(strings.TrimSpace(out), "Password: ")
	if !ok || len(secret) != 22 || !strings.HasSuffix(prefix, "Account: "+email+"\n") {
		t.Fatal("unexpected account receipt")
	}
	var account, tenant string
	err := db.QueryRow(ctx, `SELECT a.id::text,t.id::text FROM accounts a JOIN tenant_account_joins j ON j.account_id=a.id JOIN tenants t ON t.id=j.tenant_id
 WHERE a.email=$1 AND a.normalized_email='ab@gmail.com' AND a.name='a.b+signup' AND a.interface_language='zh-Hans'
 AND a.timezone='Asia/Shanghai' AND a.initialized_at IS NOT NULL AND a.last_login_at IS NULL AND a.last_login_ip IS NULL
 AND t.name='研发团队' AND t.encrypt_public_key IS NOT NULL AND j.role='owner'`, email).Scan(&account, &tenant)
	if err != nil {
		t.Fatal(err)
	}
	if k, err := os.Stat(filepath.Join(d.dir, "storage", "privkeys", tenant, "private.pem")); err != nil || k.Size() == 0 {
		t.Fatal("missing private key", err)
	}
	d.operatorCommand(false, "", "create-tenant", "--email", "ab@gmail.com")
	d.JSON("POST", "login", map[string]string{"email": email, "password": base64.StdEncoding.EncodeToString([]byte(secret))}, 200)
	if d.JSON("GET", "account/profile", nil, 200)["id"] != account {
		t.Fatal("new workspace owner could not sign in")
	}
	d.operatorCommand(true, "", "create-tenant", "--email", "second@example.org", "--language", "unknown")
	var n int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM accounts a JOIN tenant_account_joins j ON j.account_id=a.id JOIN tenants t ON t.id=j.tenant_id
 WHERE a.email='second@example.org' AND a.interface_language='en-US' AND t.name='second''s Workspace'`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestAccountEnterpriseDefaultCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name) VALUES($1,'Default')`, tenant)
	ee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Enterprise-Api-Secret-Key") != "local" {
			http.Error(w, "missing key", http.StatusForbidden)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /inner/api/info":
			_ = json.NewEncoder(w).Encode(object{"IsAllowRegister": true, "IsAllowCreateWorkspace": false})
		case "POST /inner/api/default-workspace/members":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				http.Error(w, "invalid", 400)
				return
			}
			result, err := db.Exec(r.Context(), `INSERT INTO tenant_account_joins(tenant_id,account_id,role)
    SELECT $1,id,'normal' FROM accounts WHERE id=$2 AND email='default@example.org'`, tenant, body["account_id"])
			if err != nil {
				t.Error(err)
				http.Error(w, "join failed", 500)
				return
			}
			_ = json.NewEncoder(w).Encode(object{"joined": result.RowsAffected() == 1, "message": "ok"})
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ee.Close)
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "ENTERPRISE_API_URL="+ee.URL, "ENTERPRISE_API_SECRET_KEY=local")
	d.operatorCommand(true, "", "create-tenant", "--email", "default@example.org")
	// A disabled default and no creation permission leave the registered
	// account available to the operator but never report full success.
	out := d.operatorCommand(false, "", "create-tenant", "--email", "unjoined@example.org")
	if !strings.Contains(out, "account created, workspace provisioning failed") || strings.Contains(out, "Password:") {
		t.Fatal("missing partial registration warning")
	}
	var valid bool
	if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM tenants)=1 AND (SELECT count(*) FROM accounts)=2
 AND (SELECT count(*) FROM tenant_account_joins WHERE tenant_id=$1)=1`, tenant).Scan(&valid); err != nil || !valid {
		t.Fatal(valid, err)
	}
}

func TestBuilderOriginCommand(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "REDIS_KEY_PREFIX=legacy")
	const command = "finalize-builder-origin-backfill"
	const confirmation = "--confirm-before-cutover"
	const lock = "legacy:db_upgrade_lock"
	pgtest.Exec(t, db, `INSERT INTO accounts(id,name,email,status,initialized_at,created_at,updated_at)
 SELECT lpad(to_hex(i),32,'0')::uuid,'Test','user'||i||'@example.org',
 CASE WHEN i IN(1000,1002,1003) THEN 'banned' ELSE 'active' END,
 CASE WHEN i>1000 THEN '2023-01-01'::timestamp END,'2020-01-01','2024-01-01' FROM generate_series(1,1004) i`)
	pgtest.Exec(t, db, `UPDATE accounts SET first_workspace_created_at='2001-01-01' WHERE email='user1004@example.org'`)
	pgtest.Exec(t, db, `INSERT INTO tenants(name,created_at) VALUES('first','2010-01-01'),('second','2011-01-01'),('member','2009-01-01')`)
	pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role) SELECT t.id,a.id,CASE WHEN t.name='member' THEN 'normal' ELSE 'owner' END
 FROM tenants t CROSS JOIN accounts a WHERE a.email IN('user1002@example.org','user1004@example.org')`)
	d.operatorCommand(false, "", command)
	d.operatorCommand(false, "", command, "--confirm-before-cutover=false")
	if err := d.cache.Set(lock, "other"); err != nil {
		t.Fatal(err)
	}
	d.operatorCommand(false, "", command, confirmation)
	if val, err := d.cache.Get(lock); err != nil || val != "other" {
		t.Fatal(err)
	}
	d.cache.Del(lock)
	count := func(want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, "SELECT count(first_workspace_created_at) FROM accounts").Scan(&n); err != nil || n != want || d.cache.Exists(lock) {
			t.Fatal(n, err)
		}
	}
	count(1)
	pgtest.Exec(t, db, `ALTER TABLE accounts ADD CONSTRAINT fail_page_two CHECK(first_workspace_created_at<>'2010-01-01')`)
	d.operatorCommand(false, "", command, confirmation)
	count(1000)
	pgtest.Exec(t, db, "ALTER TABLE accounts DROP CONSTRAINT fail_page_two")
	if out := d.run("worker", command, confirmation); !strings.Contains(out, `"updated":3`) {
		t.Fatal(out)
	}
	count(1003)
	if out := d.run("worker", command, confirmation); !strings.Contains(out, `"updated":0`) {
		t.Fatal(out)
	}
	var ok bool
	if err := db.QueryRow(ctx, `SELECT bool_and(updated_at='2024-01-01' AND first_workspace_created_at IS NOT DISTINCT FROM
 CASE email WHEN 'user1000@example.org' THEN NULL WHEN 'user1004@example.org' THEN '2001-01-01'::timestamp
 WHEN 'user1002@example.org' THEN '2010-01-01' ELSE coalesce(initialized_at,created_at) END) FROM accounts`).Scan(&ok); err != nil || !ok {
		t.Fatal(ok, err)
	}
	pgtest.Exec(t, db, "ALTER TABLE accounts ALTER COLUMN first_workspace_created_at TYPE date")
	d.operatorCommand(false, "", command, confirmation)
	count(1003)
}
