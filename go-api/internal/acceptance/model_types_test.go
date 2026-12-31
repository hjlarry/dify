package acceptance_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2/server"
	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestLegacyModelTypeCommand(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "REDIS_KEY_PREFIX=test")
	tenant, other := uuid.NewString(), uuid.NewString()
	a, b, link, secret := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	exec(`INSERT INTO provider_model_credentials(id,tenant_id,provider_name,model_name,model_type,credential_name,encrypted_config,updated_at) VALUES
 ($1,$3,'org/p','model','llm','key',$4,'2025-02-02'),
 ($2,$3,'org/p','model','text-generation','key','kept','2025-02-03'),
 (gen_random_uuid(),$3,'org/p','model','llm','other','unchanged','2025-02-04')`, a, b, tenant, secret)
	exec(`INSERT INTO provider_models(id,tenant_id,provider_name,model_name,model_type,credential_id,is_valid,updated_at) VALUES
 ($1,$2,'org/p','model','text-generation',$3,true,'2025-01-02'),
 (gen_random_uuid(),$2,'org/p','model','llm',null,false,'2025-01-01'),
 (gen_random_uuid(),$4,'org/p','model','llm',$3,true,'2025-01-02')`, link, tenant, a, other)
	exec(`INSERT INTO tenant_default_models(tenant_id,provider_name,model_name,model_type,updated_at) VALUES
 ($1,'p','older','embeddings','2024-01-01'),($1,'q','newer','text-embedding','2025-02-01'),
 ($2,'p','other','embeddings','2024-01-01')`, tenant, other)
	exec(`INSERT INTO provider_model_settings(id,tenant_id,provider_name,model_name,model_type,enabled,updated_at) VALUES
 ('00000000-0000-0000-0000-000000000001',$1,'p','r','rerank',false,'2024-01-01'),
 ('00000000-0000-0000-0000-000000000002',$1,'p','r','reranking',false,'2024-01-01'),
 ('00000000-0000-0000-0000-000000000003',$1,'p','r','reranking',true,'2024-01-01'),
 (gen_random_uuid(),$1,'q','r','speech2text',false,'2024-01-01')`, tenant)
	key := "test:provider_model_credentials:v2:tenant_id:" + tenant + ":id:" + link
	if err := d.cache.Set(key, "stale"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	tenants := filepath.Join(dir, "tenants")
	report := filepath.Join(dir, "events.jsonl")
	write := func(path, s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		t.Helper()
		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	cmd := []string{"data-migrate", "legacy-model-types"}
	run := func(args ...string) string { t.Helper(); return d.run("worker", append(cmd, args...)...) }
	write(report, "original")
	for _, args := range [][]string{{"--concurrency", "0"}, {"--model-types", "embeddings"}, {"--tables", "unknown"}} {
		d.operatorCommand(false, "", append([]string{cmd[0], cmd[1], "--output", report}, args...)...)
		if read() != "original" {
			t.Fatal("invalid flags replaced audit")
		}
	}
	linkPath := filepath.Join(dir, "symlink")
	if err := os.Symlink(report, linkPath); err != nil {
		t.Fatal(err)
	}
	d.operatorCommand(false, "", cmd[0], cmd[1], "--output", linkPath)
	d.operatorCommand(false, "", cmd[0], cmd[1], "--tenant-id-file", report, "--output", report)
	if read() != "original" {
		t.Fatal("non-regular audit path changed destination")
	}
	write(tenants, "\n")
	run("--apply", "--tenant-id-file", tenants, "--output", report)
	if read() != "" {
		t.Fatal("empty file ran global migration")
	}
	write(tenants, " "+tenant+" \n"+tenant+"\n")
	run("--output", report, "--tenant-id-file", tenants, "--model-types", "llm,rerank", "--model-types", "llm, text-embedding", "--concurrency", "2")
	events := func(raw string) map[string]int {
		t.Helper()
		if strings.Contains(raw, secret) || strings.Contains(raw, "encrypted_config") {
			t.Fatal("credential in event stream")
		}
		counts := map[string]int{}
		for line := range strings.SplitSeq(strings.TrimSpace(raw), "\n") {
			var ev struct {
				Event, Message, Ts string
				Attrs              object
			}
			if json.Unmarshal([]byte(line), &ev) != nil || ev.Event == "" || ev.Message == "" || ev.Ts == "" || ev.Attrs["tenant_id"] == nil {
				t.Fatal("malformed event")
			}
			counts[ev.Event]++
		}
		return counts
	}
	first := events(read())
	if first["tenant_started"] != 1 || first["group_processed"] != 4 || first["row_deleted"] != 5 || first["row_updated"] != 4 || first["cache_delete_planned"] != 3 || !d.cache.Exists(key) {
		t.Fatal(first)
	}
	if info, err := os.Stat(report); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("audit permissions", err)
	}
	only := events(run("--tenant-id-file", tenants, "--tables", "provider_model_credentials, provider_model_credentials", "--apply"))
	if only["row_updated"] != 2 || only["row_deleted"] != 1 || only["cache_deleted"] != 1 || d.cache.Exists(key) {
		t.Fatal(only)
	}
	var ok bool
	err := db.QueryRow(ctx, `SELECT
 (SELECT credential_id=$1 AND model_type='text-generation' FROM provider_models WHERE id=$2)
 AND (SELECT credential_id=$3 FROM provider_models WHERE tenant_id=$4)
 AND (SELECT count(*)=2 FROM provider_model_credentials)
 AND (SELECT encrypted_config='kept' AND model_type='llm' FROM provider_model_credentials WHERE id=$1)`, b, link, a, other).Scan(&ok)
	if err != nil || !ok {
		t.Fatal("reference-only migration changed unrelated rows", err)
	}
	out := events(run("--apply", "--concurrency", "4"))
	if out["group_processed"] != 4 || out["cache_deleted"] != 2 {
		t.Fatal(out)
	}
	err = db.QueryRow(ctx, `SELECT
 (SELECT count(*)=1 AND bool_and(id=$1 AND is_valid AND model_type='llm') FROM provider_models WHERE tenant_id=$2)
 AND (SELECT count(*)=1 AND bool_and(model_name='newer' AND provider_name='q' AND model_type='text-embedding') FROM tenant_default_models WHERE tenant_id=$2)
 AND (SELECT model_type='text-embedding' FROM tenant_default_models WHERE tenant_id=$3)
 AND (SELECT count(*)=1 AND bool_and(enabled AND model_type='rerank') FROM provider_model_settings WHERE provider_name='p')
 AND EXISTS(SELECT 1 FROM provider_model_settings WHERE model_type='speech2text')`, link, tenant, other).Scan(&ok)
	if err != nil || !ok {
		t.Fatal("wrong merge winner", err)
	}
	if out := run("--apply"); out != "" {
		t.Fatal("replay found additional work", out)
	}
}

func TestModelMigrationLock(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO provider_model_settings(tenant_id,provider_name,model_name,model_type)
 VALUES($1,'p','blocked','embeddings'),($1,'p','free','embeddings')`, tenant)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, "SELECT id FROM provider_model_settings WHERE model_name='blocked' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "audit")
	args := []string{"data-migrate", "legacy-model-types", "--tables", "provider_model_settings", "--apply", "--output", path}
	d.operatorCommand(false, "", args...)
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "lock_timeout_skipped") || !strings.Contains(string(data), "group_processed") {
		t.Fatal(err, string(data))
	}
	var ok bool
	if err = db.QueryRow(ctx, `SELECT bool_and((model_name='blocked')=(model_type='embeddings')) FROM provider_model_settings`).Scan(&ok); err != nil || !ok {
		t.Fatal(err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	d.run("worker", args...)
	if err = db.QueryRow(ctx, `SELECT bool_and(model_type='text-embedding') FROM provider_model_settings`).Scan(&ok); err != nil || !ok {
		t.Fatal(err)
	}
}

func TestModelMigrationRollback(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, old, winner, model := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO provider_model_credentials(id,tenant_id,provider_name,model_name,model_type,credential_name,encrypted_config,updated_at)
 VALUES($1,$3,'p','m','llm','c','old','2021-01-01'),($2,$3,'p','m','text-generation','c','current','2022-01-01')`, old, winner, tenant)
	pgtest.Exec(t, db, `INSERT INTO provider_models(id,tenant_id,provider_name,model_name,model_type,credential_id)
 VALUES($1,$2,'p','m','llm',$3)`, model, tenant, old)
	key := "provider_model_credentials:v2:tenant_id:" + tenant + ":id:" + model
	if err := d.cache.Set(key, "unchanged"); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, "ALTER TABLE provider_model_credentials ADD CONSTRAINT reject_winner CHECK (model_type <> 'llm') NOT VALID")
	args := []string{"data-migrate", "legacy-model-types", "--apply", "--tables", "provider_model_credentials"}
	out := d.operatorCommand(false, "", args...)
	if !strings.Contains(out, "group_failed") || strings.Contains(out, "row_deleted") || !d.cache.Exists(key) {
		t.Fatal("reported or invalidated a rolled-back merge")
	}
	var ok bool
	err := db.QueryRow(ctx, `SELECT (SELECT count(*)=2 FROM provider_model_credentials)
 AND (SELECT credential_id=$1 FROM provider_models WHERE id=$2)`, old, model).Scan(&ok)
	if err != nil || !ok {
		t.Fatal("partial merge", err)
	}
	pgtest.Exec(t, db, "ALTER TABLE provider_model_credentials DROP CONSTRAINT reject_winner")
	d.cache.Server().SetPreHook(func(p *server.Peer, cmd string, _ ...string) bool {
		if strings.EqualFold(cmd, "del") {
			p.WriteError("ERR cache unavailable")
			return true
		}
		return false
	})
	out = d.operatorCommand(false, "", args...)
	d.cache.Server().SetPreHook(nil)
	if !strings.Contains(out, "cache_delete_failed") || !strings.Contains(out, "group_processed") {
		t.Fatal("missing cache failure")
	}
	err = db.QueryRow(ctx, `SELECT (SELECT count(*)=1 FROM provider_model_credentials)
 AND (SELECT credential_id=$1 FROM provider_models WHERE id=$2)`, winner, model).Scan(&ok)
	if err != nil || !ok {
		t.Fatal("cache failure obscured commit", err)
	}
}
