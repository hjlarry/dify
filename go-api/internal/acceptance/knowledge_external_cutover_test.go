//go:build knowledgeinterop

package acceptance_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

// Keep the pinned Hono server on loopback even though its production
// entrypoint omits the hostname. No changes to the external bundle.
const localKnowledgeListener = `
import { Server } from 'node:net'
const listen = Server.prototype.listen
Server.prototype.listen = function(port, host, callback) {
  if (port !== Number(process.env.PORT) || host !== undefined) throw new Error('Unexpected listen arguments')
  return listen.call(this, port, '127.0.0.1', callback)
}
await import('./server.mjs')
`

func startExternalKnowledge(t *testing.T, d *deployment, elasticHost string) *pgxpool.Pool {
	t.Helper()
	dir := os.Getenv("KNOWLEDGE_FS_TEST_DIST")
	if dir == "" {
		t.Fatal("set KNOWLEDGE_FS_TEST_DIST to the standard apps/api/dist build")
	}
	dist, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	dist, err = filepath.Abs(dist)
	if err != nil {
		t.Fatal(err)
	}

	pool := pgtest.Empty(t)
	pgtest.Exec(t, pool, "CREATE EXTENSION vector")
	dsn := "postgres://postgres@localhost:5432/postgres?sslmode=disable&host=" + url.QueryEscape(pool.Config().ConnConfig.Host)

	socket, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := socket.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	_ = socket.Close()
	d.enableSpaces("http://"+addr, spaceKey(t))
	d.enableLifecycle()
	runtimeEnv := []string{"PATH=" + os.Getenv("PATH"),
		"KNOWLEDGE_DOCUMENT_COMPILATION_RUNTIME=on", "KNOWLEDGE_INTEGRATED_MODE_ENABLED=true", "KNOWLEDGE_DIRECT_UPLOAD_ENABLED=true", "KNOWLEDGE_DIRECT_STREAM_ENABLED=true",
		"DURABLE_DELETION_ENABLED=on", "DURABLE_DELETION_HMAC_KEY_BASE64=" + base64.StdEncoding.EncodeToString([]byte(strings.ReplaceAll(uuid.NewString(), "-", ""))),
		"DIFY_INNER_API_URL=" + d.URL, "DIFY_INNER_API_KEY=local-inner",
	}
	d.env = append(d.env, runtimeEnv...)
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=local-inner")
	if elasticHost != "" {
		d.env = append(d.env, "VECTOR_STORE=elasticsearch", "ELASTICSEARCH_HOST="+elasticHost, "ELASTICSEARCH_PASSWORD="+os.Getenv("KNOWLEDGE_FS_TEST_ELASTICSEARCH_PASSWORD"),
			"KNOWLEDGE_FS_BACKGROUND_WORKER_ENABLED=true", "KNOWLEDGE_FS_BACKGROUND_ENGINE_PATH="+filepath.Join(dist, "celery-worker.mjs"), "KNOWLEDGE_FS_BACKGROUND_DATABASE_URL="+dsn, "KNOWLEDGE_FS_BACKGROUND_POLL_INTERVAL_SECONDS=2")
	}
	d.start("api")
	d.Login()

	keys, _ := d.service("", "GET", "/console/api/knowledge-fs/.well-known/jwks.json", nil, 200)
	external := append(runtimeEnv, "DATABASE_URL="+dsn, "NODE_ENV=production", "DEPLOYMENT_EDITION=ENTERPRISE",
		"KNOWLEDGE_BACKGROUND_EXECUTION=celery", "DIFY_ROOT_KNOWLEDGE_BACKGROUND_EXECUTION_OVERRIDE=celery", "PORT="+port,
		"KNOWLEDGE_FS_CAPABILITY_V2_ENABLED=true", "KNOWLEDGE_FS_CAPABILITY_V2_PUBLIC_JWKS="+string(keys))
	migrate := exec.CommandContext(t.Context(), "node", filepath.Join(dist, "migrate.mjs"))
	migrate.Dir, migrate.Env = dist, external
	if out, err := migrate.CombinedOutput(); err != nil || len(out) == 0 {
		t.Fatalf("KnowledgeFS migration: %v %s", err, out)
	}
	ctx, cancel := context.WithCancel(t.Context())
	server := exec.CommandContext(ctx, "node", "--input-type=module", "-e", localKnowledgeListener)
	server.Dir, server.Env = dist, external
	var logs bytes.Buffer
	server.Stdout, server.Stderr = &logs, &logs
	if err := server.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		_ = server.Wait()
		if t.Failed() {
			data := logs.Bytes()
			t.Log(string(data[max(0, len(data)-4096):]))
		}
	})
	d.await("KnowledgeFS service", func() bool {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err != nil {
			return false
		}
		conn.Close()
		return true
	})
	return pool
}

// A legacy space lives only in the external database before the inventory.
// Verify both durable remote acknowledgements, then read it via the Console.
func TestKnowledgeFSExternalCutover(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	pool := startExternalKnowledge(t, d, "")

	tenant, remote := d.Tenant, uuid.NewString()
	var owner string
	if err := db.QueryRow(t.Context(), "SELECT account_id::text FROM tenant_account_joins WHERE tenant_id=$1 AND role='owner'", tenant).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, pool, "INSERT INTO knowledge_spaces(id,tenant_id,slug,name,created_at,updated_at,revision) VALUES($1,$2,'legacy','Older workspace',now(),now(),17)", remote, tenant)
	d.prepareCutover(tenant, owner, remote)
	freeze := d.controlCommand(transitionArgs(tenant, "4", "freeze")...)
	if freeze["phase"] != "frozen" {
		t.Fatal(freeze)
	}

	d.controlCommand("final-delta", "--input", controlFile(t, cutoverDelta(tenant, 5)))
	args := transitionArgs(tenant, "6", "cutover")
	args[len(args)-1] = time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	activated := d.controlCommand(args...)
	if activated["phase"] != "cutover" {
		t.Fatal(activated)
	}

	var freezeID string
	var tasks, version int64
	if err := pool.QueryRow(t.Context(), "SELECT freeze_id,source_task_watermark,freeze_revision FROM dify_integration_freezes WHERE tenant_id=$1", tenant).Scan(&freezeID, &tasks, &version); err != nil || tasks != 4 || version != 5 || freezeID != freeze["remote_freeze_id"] {
		t.Fatal(err, tasks, version)
	}
	var activationID string
	if err := pool.QueryRow(t.Context(), "SELECT activation_id,activation_revision FROM dify_integration_states WHERE tenant_id=$1", tenant).Scan(&activationID, &version); err != nil || version != 7 || activationID != activated["remote_activation_id"] {
		t.Fatal(err, version)
	}
	listing := d.JSON("GET", "knowledge-fs/spaces", nil, 200)
	rows := listing["data"].([]any)
	if len(rows) != 1 {
		t.Fatal(listing)
	}
	row := rows[0].(object)
	summary := row["technical_summary"].(object)
	if row["knowledge_space_id"] != remote || row["owner_account_id"] != owner || row["technical_status"] != "available" || summary["revision"] != float64(17) || summary["name"] != "Older workspace" {
		t.Fatal(row)
	}
	d.controlCommand("smoke", "--tenant-id", tenant, "--expected-cas-version", "7", "--input", controlFile(t, smokeEvidence(tenant, owner)))
	d.controlCommand(observationStart(tenant, "8")...)
	d.controlCommand("observe", "--tenant-id", tenant, "--expected-cas-version", "9", "--observed-at", "2026-01-08T01:00:00Z")
	paused := d.controlCommand("rollback", "--tenant-id", tenant, "--expected-cas-version", "10", "--at", "2026-01-09T00:00:00Z")
	if paused["phase"] != "frozen" || paused["remote_activation_id"] != activationID || paused["feature_state"].(object)["legacy_acl_read_only"] != true {
		t.Fatal(paused)
	}
	d.JSON("GET", "knowledge-fs/spaces", nil, 503)
	args[4] = "11"
	args[6] = "2026-01-09T01:00:00Z"
	resumed := d.controlCommand(args...)
	if resumed["remote_activation_id"] == activationID || resumed["rolled_back_at"] != nil || resumed["smoke_results"] != nil {
		t.Fatal(resumed)
	}
	if err := pool.QueryRow(t.Context(), "SELECT activation_id,activation_revision FROM dify_integration_states WHERE tenant_id=$1", tenant).Scan(&activationID, &version); err != nil || version != 12 || activationID != resumed["remote_activation_id"] {
		t.Fatal(err, version)
	}
	d.JSON("GET", "knowledge-fs/spaces", nil, 200)

}
