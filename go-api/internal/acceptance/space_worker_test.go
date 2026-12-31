//go:build knowledgeinterop

package acceptance_test

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

// TestKnowledgeFSExternalWorker uses the standard KnowledgeFS build matched
// by go-api/knowledge-fs-contract/source-provenance.json. Its database must
// remain separate from Dify even when both processes inherit DATABASE_URL.
func TestKnowledgeFSExternalWorker(t *testing.T) {
	dist, err := filepath.EvalSymlinks(os.Getenv("KNOWLEDGE_FS_TEST_DIST"))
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
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	runtimeEnv := []string{"PATH=" + os.Getenv("PATH"), "KNOWLEDGE_DOCUMENT_COMPILATION_RUNTIME=on", "DURABLE_DELETION_ENABLED=on", "DURABLE_DELETION_HMAC_KEY_BASE64=" + base64.StdEncoding.EncodeToString([]byte(strings.ReplaceAll(uuid.NewString(), "-", ""))), "DIFY_INNER_API_URL=" + d.URL, "DIFY_INNER_API_KEY=local-inner"}
	cmd := exec.CommandContext(t.Context(), "node", filepath.Join(dist, "migrate.mjs"))
	cmd.Dir = dist
	cmd.Env = append(runtimeEnv, "DATABASE_URL="+dsn, "NODE_ENV=production")
	if out, err := cmd.CombinedOutput(); err != nil || len(out) == 0 {
		t.Fatalf("migrate: %v %s", err, out)
	}
	d.env = append(d.env, runtimeEnv...)
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "ENTERPRISE_API_URL=http://127.0.0.1:1", "ENTERPRISE_API_SECRET_KEY=local-enterprise",
		"INNER_API_KEY_FOR_PLUGIN=local-inner", "KNOWLEDGE_FS_BACKGROUND_WORKER_ENABLED=true", "KNOWLEDGE_FS_BACKGROUND_ENGINE_PATH="+filepath.Join(dist, "celery-worker.mjs"), "KNOWLEDGE_FS_BACKGROUND_DATABASE_URL="+dsn, "KNOWLEDGE_FS_BACKGROUND_POLL_INTERVAL_SECONDS=2")
	d.start("api")
	publish := func(operation string, payload object, queue string) string {
		id := uuid.NewString()
		d.service("", "POST", "/inner/api/knowledge-fs/background/jobs", object{"id": id, "type": operation, "payload": payload}, 202, map[string]string{"X-Inner-Api-Key": "local-inner"})
		key := "go:knowledge-fs:" + queue + ":body:" + id
		if !d.cache.Exists(key) {
			t.Fatal("missing delivery", key)
		}
		return key
	}
	compile := func() string {
		return publish("document.compile", object{"attemptId": uuid.NewString()}, domain.SpaceDocumentQueue)
	}
	// Only periodic jobs can have opened an external connection at this point.
	stop := d.start("worker")
	d.await("KnowledgeFS database sweep", func() bool {
		var active bool
		err := pool.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND backend_type='client backend')`).Scan(&active)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range d.cache.Keys() {
			if strings.HasPrefix(key, "go:knowledge-fs:sweeps:") {
				return active
			}
		}
		return false
	})
	stop()
	// An unknown compilation has a terminal result. An invalid publication
	// fingerprint asks for retry in the pinned executor.
	first := compile()
	quality := publish("quality.page-index-findability", object{"compilationAttemptId": uuid.NewString(), "publicationFingerprint": "none"}, domain.SpaceMaintenanceQueue)
	stop = d.start("worker")
	d.await("terminal compilation", func() bool { return !d.cache.Exists(first) })
	d.await("retryable quality result", func() bool {
		body, err := d.cache.Get(quality)
		var job domain.SpaceJob
		return err == nil && json.Unmarshal([]byte(body), &job) == nil && job.Retries > 0
	})
	stop()
	second := compile()
	d.start("worker")
	d.await("compilation after worker restart", func() bool { return !d.cache.Exists(second) })
}
