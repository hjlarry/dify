package acceptance_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

// Exercise signed storage calls without an external bucket or credentials.
func TestObjectKeyStorage(t *testing.T) {
	var mu sync.Mutex
	keys := map[string][]byte{}
	reads := map[string]int{}
	const prefix = "/test/root/privkeys/"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Path
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, "/private.pem") || r.Header.Get("Authorization") == "" {
			t.Error("unexpected object request", r.Method, name)
			http.Error(w, "invalid", 400)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "PUT":
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("missing create precondition")
				w.WriteHeader(400)
				return
			}
			if _, exists := keys[name]; exists {
				w.WriteHeader(412)
				return
			}
			data, err := io.ReadAll(r.Body)
			if err != nil || len(data) == 0 {
				t.Error("empty object", err)
				w.WriteHeader(400)
				return
			}
			keys[name] = data
		case "GET":
			data, ok := keys[name]
			if !ok {
				w.WriteHeader(404)
				return
			}
			reads[name]++
			_, _ = w.Write(data)
		default:
			t.Error("unexpected method", r.Method)
			w.WriteHeader(400)
		}
	}))
	t.Cleanup(srv.Close)
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "STORAGE_TYPE=opendal", "OPENDAL_SCHEME=s3", "OPENDAL_S3_ENDPOINT="+srv.URL,
		"OPENDAL_S3_ROOT=/root/", "OPENDAL_S3_BUCKET=test", "OPENDAL_S3_ACCESS_KEY_ID=local", "OPENDAL_S3_SECRET_ACCESS_KEY="+uuid.NewString(), "OPENDAL_S3_REGION=us-east-1", "ALLOW_CREATE_WORKSPACE=true")
	stop := d.start("api")
	d.Login()
	d.openModel()
	_, key := d.publish(graphLLM)
	stop()
	d.operatorCommand(true, "", "provision-deployment-credential-key")
	d.operatorCommand(true, "", "create-tenant", "--email", "second@example.org")
	d.cache.FlushAll()
	d.start("api")
	d.runApp(key)
	var instance string
	if err := db.QueryRow(t.Context(), "SELECT instance_id FROM dify_setups").Scan(&instance); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(d.dir, "storage", "privkeys")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("local key directory created")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 3 || len(keys[prefix+"deployments/"+instance+"/private.pem"]) == 0 || reads[prefix+d.Tenant+"/private.pem"] == 0 {
		t.Fatal("expected two workspace keys, one installation key and an uncached read")
	}
}
