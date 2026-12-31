package adapter

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestTiDBBatchProtocol(t *testing.T) {
	var mode atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
			w.Header().Set("WWW-Authenticate", `Digest realm="test", nonce="issued", qop="auth"`)
			w.WriteHeader(401)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/clusters:batchCreate":
			var req struct{ Requests []struct{ Cluster fields } }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Requests) != 2 {
				t.Error(err)
				return
			}
			for i, name := range []string{"first", "second"} {
				c := req.Requests[i].Cluster
				if c["displayName"] != name || c["rootPassword"] != "pw-"+name || c["region"].(fields)["name"] != "region" || c["labels"].(fields)["tidb.cloud/project"] != "p" || c["spendingLimit"].(fields)["monthly"] != 42.0 {
					t.Error("incorrect batch payload")
				}
			}
			switch mode.Load() {
			case 1:
				_, _ = w.Write([]byte(`{"clusters":[{"clusterId":"first-id","displayName":"first"}]}`))
			case 2:
				_, _ = w.Write([]byte(`{"clusters":[{"clusterId":"first-id","displayName":"foreign"}]}`))
			case 3:
				_, _ = w.Write([]byte(`{"clusters":[{"clusterId":"same","displayName":"first"},{"clusterId":"same","displayName":"second"}]}`))
			default:
				_, _ = w.Write([]byte(`{"clusters":[{"clusterId":"second-id","displayName":"second"},{"clusterId":"first-id","displayName":"first"}]}`))
			}
		case "GET /v1/clusters/first-id":
			_, _ = w.Write([]byte(`{"endpoints":{"public":{"host":"gateway01.example"}}}`))
		case "GET /v1/clusters/second-id":
			w.WriteHeader(503)
		case "GET /v1/clusters:batchGet":
			if r.URL.Query().Get("view") != "BASIC" || !slices.Equal(r.URL.Query()["clusterIds"], []string{"second-id", "first-id"}) {
				t.Error(r.URL.Query())
			}
			switch mode.Load() {
			case 1:
				_, _ = w.Write([]byte(`{"clusters":[{"clusterId":"first-id","state":"CREATING"},{"clusterId":"second-id","state":"ACTIVE","userPrefix":"second"}]}`))
			case 2:
				_, _ = w.Write([]byte(`{"clusters":[{"clusterId":"foreign","state":"ACTIVE","userPrefix":"foreign"}]}`))
			default:
				_, _ = w.Write([]byte(`{"clusters":[{"clusterId":"first-id","state":"ACTIVE","userPrefix":"first"},{"clusterId":"second-id","state":"ACTIVE","userPrefix":"second","endpoints":{"public":{"host":"gateway02.example"}}}]}`))
			}
		default:
			t.Error(r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	ctx := t.Context()
	api := NewTiDBCloud(server.URL+"/v1", "public", "private", "p", "region", 42)
	check := NewTiDBStatus(server.URL+"/v1", "public", "private")
	jobs := []domain.IdleTiDB{{ID: "one", Name: "first", Password: "pw-first"}, {ID: "two", Name: "second", Password: "pw-second"}}
	created, err := api.CreateBatch(ctx, jobs)
	if err != nil || len(created) != 2 || created[0].ID != "two" || created[0].Endpoint != "" || created[1].Endpoint != "https://qdrant-gateway01.example" || created[1].Password != "" {
		t.Fatal("create result", err)
	}
	ready, err := check(ctx, created)
	if err != nil || len(ready) != 2 || ready[0].Account != "first.root" || ready[0].Endpoint != created[1].Endpoint || ready[1].Endpoint != "https://qdrant-gateway02.example" {
		t.Fatal(err, ready)
	}
	mode.Store(1)
	if rows, err := api.CreateBatch(ctx, jobs); err == nil || len(rows) != 1 || rows[0].ID != "one" {
		t.Fatal("lost partial result")
	}
	if rows, err := check(ctx, created); err != nil || len(rows) != 1 || rows[0].Account != "second.root" || rows[0].Endpoint != "" {
		t.Fatal(err, rows)
	}
	mode.Store(2)
	if _, err := check(ctx, created); err == nil {
		t.Fatal("accepted foreign cluster")
	}
	for _, n := range []int32{2, 3} {
		mode.Store(n)
		if rows, err := api.CreateBatch(ctx, jobs); err == nil || len(rows) != 0 {
			t.Fatal("accepted ambiguous cluster identity")
		}
	}
	for _, invalid := range [][]domain.IdleTiDB{nil, make([]domain.IdleTiDB, 21), {{ClusterID: "../foreign"}}, {created[0], created[0]}} {
		if _, err := check(ctx, invalid); err == nil {
			t.Fatal("invalid batch accepted")
		}
	}
}
