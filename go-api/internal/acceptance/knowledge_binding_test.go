package acceptance_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func spaceBindingDeployment(t *testing.T, tenant string, key []byte) *deployment {
	pool := pgtest.Open(t)
	pgtest.Exec(t, pool, `INSERT INTO tenants(id,name) VALUES ($1,'tenant')`, tenant)
	pgtest.Exec(t, pool, `INSERT INTO tidb_auth_bindings(id,tenant_id,cluster_id,cluster_name,active,status,account,password,qdrant_endpoint) VALUES ($1,$2,'cluster','tenant',true,'ACTIVE','service.root','local-private','https://q.example')`, uuid.NewString(), tenant)
	d := isolated(t, pool, modelDaemon(t))
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	d.env = append(d.env, "VECTOR_STORE=tidb_on_qdrant", "INNER_API_KEY_FOR_PLUGIN=trusted-key", "KNOWLEDGE_TIDB_BINDING_KEY="+hex.EncodeToString(key))
	return d
}

func TestKnowledgeFSTiDBBinding(t *testing.T) {
	tenant := uuid.NewString()
	key := []byte(strings.Repeat("X", 32))
	d := spaceBindingDeployment(t, tenant, key)
	const path = "/inner/api/knowledge-fs/tidb-binding"
	auth := map[string]string{"X-Inner-Api-Key": "trusted-key"}
	data := object{"tenant_id": tenant, "nonce": strings.Repeat("a", 32), "allow_create": false, "issued_at": time.Now().Unix()}
	post := func(want int, retry string) {
		body, h := d.service("", "POST", path, data, want, auth)
		if h.Get("Cache-Control") != "no-store" || h.Get("Retry-After") != retry || strings.Contains(string(body), "local-private") || strings.Contains(string(body), "service.root") {
			t.Fatal(want, "invalid binding response")
		}
		if want == 200 {
			var v object
			if json.Unmarshal(body, &v) != nil || len(v) != 1 || v["sealed"] == nil {
				t.Fatal("expected sealed response")
			}
		}
	}
	sign := func() {
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte("kfs-tidb-request-v1\n"))
		mac.Write(raw)
		auth["X-Knowledge-FS-Signature"] = hex.EncodeToString(mac.Sum(nil))
	}
	stop := d.start("api")
	d.service("", "POST", path, data, 404)
	post(403, "")
	data["extra"] = true
	sign()
	post(400, "")
	delete(data, "extra")
	post(403, "")
	sign()
	post(200, "")
	stop()
	d.start("api")
	post(403, "")
	pgtest.Exec(t, d.Storage.PG, `UPDATE tidb_auth_bindings SET status='CREATING',cluster_id='' WHERE tenant_id=$1`, tenant)
	for _, create := range []bool{false, true} {
		data["nonce"] = strings.ReplaceAll(uuid.NewString(), "-", "")
		data["allow_create"] = create
		sign()
		post(503, map[bool]string{true: "5"}[create])
	}
	data["nonce"] = strings.Repeat("x", 4097)
	post(413, "")
}
