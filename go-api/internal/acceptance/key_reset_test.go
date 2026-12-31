package acceptance_test

import (
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestWorkspaceResetCommand(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	d.openModel()
	_, token := d.publish(graphLLM)
	stop()
	const command = "reset-encrypt-key-pair"
	var original, instance string
	if err := db.QueryRow(ctx, "SELECT t.encrypt_public_key,s.deployment_credential_key_ref FROM tenants t CROSS JOIN dify_setups s").Scan(&original, &instance); err != nil {
		t.Fatal(err)
	}
	check := func(rotated bool, want int) {
		t.Helper()
		var same, durable bool
		var providers int
		if err := db.QueryRow(ctx, `SELECT t.encrypt_public_key=$1,s.deployment_credential_key_ref=$2,
   (SELECT COUNT(*) FROM providers WHERE tenant_id=t.id AND provider_type='custom')
   FROM tenants t CROSS JOIN dify_setups s`, original, instance).Scan(&same, &durable, &providers); err != nil || same == rotated || !durable || providers != want {
			t.Fatal("unexpected key reset effects", same, durable, providers, err)
		}
	}
	check(false, 1)
	for _, edition := range []string{"CLOUD", "unknown"} {
		d.env = append(d.env, "DEPLOYMENT_EDITION="+edition)
		d.operatorCommand(false, "", command, "--yes")
	}
	d.env = append(d.env, "DEPLOYMENT_EDITION=COMMUNITY")
	d.operatorCommand(false, "no\n", command)
	d.operatorCommand(false, "", command)
	d.operatorCommand(false, "", command, "--recover-only", "--yes")
	if out := d.operatorCommand(true, "", command, "--dry-run"); !strings.Contains(out, `"workspaces":1`) || !strings.Contains(out, `"dry_run":true`) {
		t.Fatal("unexpected reset preview")
	}
	check(false, 1)
	if out := d.operatorCommand(true, "yes\n", command); !strings.Contains(out, "permanently remove") || strings.Contains(out, "KEY-----") {
		t.Fatal("missing confirmation or leaked key")
	}
	check(true, 0)
	d.start("api")
	d.SignIn()
	d.openModel()
	d.runApp(token)
	check(true, 1)
	d.operatorCommand(true, "", command, "--recover-only")
	check(true, 1)
}
