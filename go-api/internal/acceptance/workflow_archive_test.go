package acceptance_test

import (
	"archive/zip"
	"bytes"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func archiveBilling(t *testing.T, tenant string, paid *atomic.Bool) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Billing-Api-Secret-Key") != "test-billing" {
			t.Error("billing identity")
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/account/in-freeze":
			_, _ = fmt.Fprint(w, `{"data":false,"freezeType":""}`)
		case "/v1/subscription/cleanup/whitelist":
			_, _ = fmt.Fprint(w, `{"data":[]}`)
		case "/v1/subscription/plan/batch":
			plan := "sandbox"
			if paid.Load() {
				plan = "team"
			}
			_ = json.NewEncoder(w).Encode(object{"data": object{tenant: object{"plan": plan, "expiration_date": -1}}})
		case "/v1/subscription/info":
			if r.URL.Query().Get("tenant_id") != tenant {
				t.Error("billing tenant")
			}
			plan := "sandbox"
			if paid.Load() {
				plan = "team"
			}
			q := object{"size": 0, "limit": 100}
			_ = json.NewEncoder(w).Encode(object{"enabled": true, "subscription": object{"plan": plan, "interval": "month"}, "members": q, "apps": q, "knowledge_rate_limit": q, "documents_upload_quota": q, "vector_space": q, "next_credit_reset_date": 100, "workflow_max_tree_depth": 8})
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func archiveObjects(t *testing.T, objects map[string][]byte) string {
	t.Helper()
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=archive/") && q.Get("X-Amz-Signature") == "" {
			t.Error("unsigned archive operation")
			w.WriteHeader(401)
			return
		}
		if q.Get("list-type") == "2" {
			bucket := strings.TrimSuffix(r.URL.Path, "/") + "/"
			w.Header().Set("Content-Type", "application/xml")
			_, _ = fmt.Fprint(w, "<ListBucketResult><IsTruncated>false</IsTruncated>")
			for key := range objects {
				if strings.HasPrefix(key, bucket+q.Get("prefix")) {
					_, _ = fmt.Fprintf(w, "<Contents><Key>%s</Key></Contents>", strings.TrimPrefix(key, bucket))
				}
			}
			_, _ = fmt.Fprint(w, "</ListBucketResult>")
			return
		}
		key := r.URL.Path
		switch r.Method {
		case "GET", "HEAD":
			data, ok := objects[key]
			if !ok {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			if r.Method == "GET" {
				_, _ = w.Write(data)
			}
		case "PUT":
			archive := strings.HasPrefix(key, "/archives/workflow-runs/v2/")
			download := strings.HasPrefix(key, "/exports/workflow-runs/downloads/v1/")
			index := archive && strings.HasSuffix(key, "/index.json")
			if !archive && !download || !index && r.Header.Get("If-None-Match") != "*" {
				t.Error("invalid archive destination")
			}
			if _, exists := objects[key]; exists && r.Header.Get("If-None-Match") == "*" {
				w.WriteHeader(412)
				return
			}
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			objects[key] = data
		case "DELETE":
			delete(objects, key)
			w.WriteHeader(204)
		default:
			t.Error("unexpected object method", r.Method)
			w.WriteHeader(400)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func (d *deployment) seedArchive(tenant string) map[string][]byte {
	d.T.Helper()
	data, err := os.ReadFile("../app/adapter/testdata/archive/logs.parquet")
	if err != nil {
		d.T.Fatal(err)
	}
	const shard = "00-of-01"
	prefix := fmt.Sprintf("workflow-runs/v2/tenant_prefix=%s/tenant_id=%s/year=2025/month=03/shard=%s/bundle=unit", tenant[:1], tenant, shard)
	key := prefix + "/workflow_runs.parquet"
	raw, _ := json.Marshal(object{"schema_version": "2.0", "archive_format": "parquet", "object_prefix": prefix, "tenant_id": tenant, "year": 2025, "month": 3, "shard": shard, "bundle_id": "unit", "tables": object{"workflow_runs": object{"row_count": 3, "size_bytes": len(data), "checksum": fmt.Sprintf("%x", md5.Sum(data)), "object_key": key}}})
	pgtest.Exec(d.T, d.Storage.PG, `INSERT INTO workflow_run_archive_bundles (tenant_id,year,month,shard,bundle_id,workflow_run_count,row_count,archive_bytes,archived_at)
 VALUES ($1,2025,3,$2,'unit',3,3,$3,'2025-04-02T10:18:23.12345')`, tenant, shard, len(data)+len(raw))
	return map[string][]byte{"/archives/" + key: data, "/archives/" + prefix + "/manifest.json": raw}
}

func TestWorkflowArchiveJourney(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	const root = "workflow-run-archives"
	stop := d.start("api")
	d.Login()
	d.JSON("GET", root, nil, 404)
	stop()
	var paid atomic.Bool
	objects := d.seedArchive(d.Tenant)
	other := uuid.NewString()
	d.seedArchive(other)
	d.env = append(d.env, "DEPLOYMENT_EDITION=CLOUD", "BILLING_API_URL="+archiveBilling(t, d.Tenant, &paid), "BILLING_API_SECRET_KEY=test-billing",
		"ARCHIVE_STORAGE_ENABLED=true", "ARCHIVE_STORAGE_ARCHIVE_BUCKET=archives", "ARCHIVE_STORAGE_EXPORT_BUCKET=exports", "ARCHIVE_STORAGE_ENDPOINT="+archiveObjects(t, objects), "ARCHIVE_STORAGE_ACCESS_KEY=archive", "ARCHIVE_STORAGE_SECRET_KEY=local-only", "ARCHIVE_STORAGE_ADDRESS_STYLE=path", "AWS_EC2_METADATA_DISABLED=true")
	stop = d.start("api")
	d.SignIn()
	d.JSON("GET", root, nil, 403)
	paid.Store(true)
	period := object{"year": 2025, "month": 3}
	request := func() object { return d.JSON("POST", root+"/downloads", period, 202) }
	months := func() []any { return d.JSON("GET", root, nil, 200)["months"].([]any) }
	list := months()
	if len(list) != 1 || list[0].(object)["latest_archived_at"] != "2025-04-02T10:18:23.123450" || list[0].(object)["workflow_run_count"] != 3.0 {
		t.Fatal(list)
	}
	d.JSON("POST", root+"/downloads", object{"year": 2025, "month": 13}, 400)
	d.JSON("POST", root+"/downloads", object{"year": 2025, "month": 4}, 404)
	first := request()
	id := first["download_id"].(string)
	if first["status"] != "pending" || len(id) != 32 || request()["download_id"] != id || first["tenant_id"] != nil || first["requested_by"] != nil {
		t.Fatal(first)
	}
	path := root + "/downloads/" + id
	d.JSON("GET", path+"/file", nil, 409)
	stop()
	d.start("api")
	d.SignIn()
	worker := d.start("worker")
	deadline := time.Now().Add(15 * time.Second)
	for {
		got := d.JSON("GET", path, nil, 200)
		if got["status"] == "ready" {
			if got["file_name"] != "workflow-run-logs-2025-03.zip" || got["file_size_bytes"].(float64) <= 0 || got["storage_key"] != nil {
				t.Fatal(got)
			}
			break
		}
		if got["status"] == "failed" || time.Now().After(deadline) {
			t.Fatal(got)
		}
		time.Sleep(80 * time.Millisecond)
	}
	if months()[0].(object)["download_task"].(object)["status"] != "ready" {
		t.Fatal("missing task")
	}
	get := func(client *http.Client, url string) (*http.Response, error) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "GET", url, nil)
		if err != nil {
			t.Fatal(err)
		}
		return client.Do(req)
	}
	client := *d.Client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	plain, err := get(&client, d.URL+"/console/api/"+path)
	if err != nil {
		t.Fatal(err)
	}
	_ = plain.Body.Close()
	if plain.StatusCode != 401 {
		t.Fatal("unexpected CSRF exemption", plain.StatusCode)
	}
	resp, err := get(&client, d.URL+"/console/api/"+path+"/file")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	link, err := resp.Location()
	if err != nil || resp.StatusCode != 302 || link.Query().Get("X-Amz-Expires") != "3600" || link.Query().Get("X-Amz-Signature") == "" {
		t.Fatal("invalid signed redirect", resp.StatusCode, err)
	}
	readURL := func(status int) []byte {
		t.Helper()
		resp, err := get(http.DefaultClient, link.String())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status {
			t.Fatal(resp.StatusCode, err)
		}
		return raw
	}
	raw := readURL(200)
	zipFile, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(zipFile.File) != 1 || zipFile.File[0].Name != "workflow-run-logs-2025-03/workflow_runs.csv" {
		t.Fatal(err)
	}
	f, err := zipFile.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	csv, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || !bytes.Contains(csv, []byte("'=danger")) {
		t.Fatal(string(csv), err)
	}
	worker()
	remove := func(status int) object { return d.JSON("DELETE", root+"/2025/3", nil, status) }
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='admin' WHERE tenant_id=$1", d.Tenant)
	remove(403)
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='owner' WHERE tenant_id=$1", d.Tenant)
	if got := remove(202); got["status"] != "pending" {
		t.Fatal(got)
	}
	d.JSON("GET", path, nil, 404)
	d.JSON("GET", path+"/file", nil, 404)
	d.JSON("POST", root+"/downloads", period, 409)
	if view := months()[0].(object); view["download_task"] != nil || view["deletion_status"] != "pending" {
		t.Fatal(view)
	}
	d.start("worker")
	deadline = time.Now().Add(15 * time.Second)
	for len(months()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal(months())
		}
		time.Sleep(80 * time.Millisecond)
	}
	readURL(404)
	if got := remove(202); got["status"] != "completed" {
		t.Fatal(got)
	}
	var n int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM workflow_run_archive_bundles WHERE tenant_id=$1", other).Scan(&n); err != nil || n != 1 {
		t.Fatal("foreign rows", err, n)
	}
}
