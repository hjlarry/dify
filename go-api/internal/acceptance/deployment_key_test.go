package acceptance_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestDeploymentKeyCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	const command = "provision-deployment-credential-key"
	id := uuid.NewString()
	path := filepath.Join(d.dir, "storage", "privkeys", "deployments", id, "private.pem")
	run := func(success bool) {
		t.Helper()
		out := d.operatorCommand(success, "", command)
		if strings.Contains(out, "KEY-----") || strings.Contains(out, id) || strings.Contains(out, "privkeys/") || strings.Contains(out, "initialized.") != success {
			t.Fatal("unexpected key initialization output")
		}
	}
	run(false)
	pgtest.Exec(t, db, "INSERT INTO dify_setups(version) VALUES('1.21.1')")
	run(false)
	pgtest.Exec(t, db, "UPDATE dify_setups SET instance_id='broken'")
	run(false)
	pgtest.Exec(t, db, "UPDATE dify_setups SET instance_id=$1", id)
	run(true)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	reference := func() string {
		t.Helper()
		var public string
		if err := db.QueryRow(t.Context(), "SELECT deployment_credential_key_ref FROM dify_setups").Scan(&public); err != nil || !strings.HasPrefix(public, "-----BEGIN PUBLIC KEY-----") {
			t.Fatal("missing public reference", err)
		}
		return public
	}
	first := reference()
	run(true)
	pgtest.Exec(t, db, "UPDATE dify_setups SET deployment_credential_key_ref=NULL")
	run(true)
	if first != reference() {
		t.Fatal("changed public reference on recovery")
	}
	pgtest.Exec(t, db, "UPDATE dify_setups SET deployment_credential_key_ref='mismatch'")
	run(false)
	if stored, err := os.ReadFile(path); err != nil || !bytes.Equal(stored, before) {
		t.Fatal("overwritten private material")
	}
	pgtest.Exec(t, db, "UPDATE dify_setups SET deployment_credential_key_ref=$1", first)
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	run(false)
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("replaced a lost key")
	}
	if err = os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, "UPDATE dify_setups SET deployment_credential_key_ref=NULL")
	run(false)
	if stored, err := os.ReadFile(path); err != nil || string(stored) != "invalid" {
		t.Fatal("replaced invalid material")
	}
}
