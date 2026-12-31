package acceptance_test

import (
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

func (d *deployment) accountCommand(success bool, input string, args ...string) string {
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
		out := d.accountCommand(tc.ok, secret+"\n"+tc.confirm+"\n", "reset-password", "--email", "ab@gmail.com")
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
	d.accountCommand(false, "short\nshort\n", "reset-password", "--email", "ab@gmail.com")
	d.accountCommand(false, secret+"\n"+secret+"\n", "reset-password", "--email", "absent@example.org")
	for _, bad := range []string{"bad..value@example.org", "bad@x", "a.b+new@googlemail.com"} {
		d.accountCommand(false, "", "reset-email", "--email", "mixed@example.org", "--new-email", bad, "--email-confirm", bad)
	}
	d.accountCommand(false, "mixed@example.org\nNew@ME.com\nwrong\n", "reset-email")
	d.accountCommand(true, "mixed@example.org\nNew@ME.com\nNew@ME.com\n", "reset-email")
	var valid bool
	if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM accounts a JOIN account_integrates i ON i.account_id=a.id
 WHERE a.email='new@me.com' AND a.normalized_email='new@icloud.com' AND a.status='banned')
 AND EXISTS(SELECT 1 FROM accounts WHERE name='Old' AND password IS NULL)`).Scan(&valid); err != nil || !valid {
		t.Fatal(valid, err)
	}
	pgtest.Exec(t, db, `INSERT INTO accounts(name,email,status) VALUES('Duplicate','ab@gmail.com','active')`)
	d.accountCommand(false, secret+"\n"+secret+"\n", "reset-password", "--email", "ab@gmail.com")
}
