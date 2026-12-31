package adapter

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTiDBProvisioning(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
			w.Header().Set("WWW-Authenticate", `Digest realm="test", nonce="issued", qop="auth"`)
			w.WriteHeader(401)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/clusters":
			var body fields
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["displayName"] != "demo" || body["rootPassword"] != "generated" || body["spendingLimit"].(fields)["monthly"] != 12.0 || body["labels"].(fields)["tidb.cloud/project"] != "id" || body["region"].(fields)["name"] != "region" {
				t.Error("unexpected create payload")
			}
			_, _ = w.Write([]byte(`{"clusterId":"test-id"}`))
		case "GET /v1/clusters/test-id":
			_, _ = w.Write([]byte(`{"state":"ACTIVE","userPrefix":"demo","endpoints":{"public":{"host":"test.example","port":"4000"}}}`))
		case "GET /v1/clusters/other":
			_, _ = w.Write([]byte(`{"endpoints":{"public":{"host":"example.org","port":70000}}}`))
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	cloud := NewTiDBCloud(server.URL+"/v1", "public", "private", "id", "region", 12)
	ctx := t.Context()
	id, err := cloud.Create(ctx, "demo", "generated")
	if err != nil || id != "test-id" {
		t.Fatal(err)
	}
	meta := NewTiDBSQL(server.URL+"/v1", "public", "private")
	host, port, err := meta(ctx, id)
	if err != nil || host != "test.example" || port != 4000 {
		t.Fatal(host, port, err)
	}
	for _, invalid := range []string{"../test-id", "other", ""} {
		if host, port, err = meta(ctx, invalid); err == nil || host != "" || port != 0 {
			t.Fatal(invalid, host, port, err)
		}
	}
	if NewTiDBSQL(server.URL+"/v1", "", "private") != nil {
		t.Fatal("missing public key")
	}
	account, endpoint, err := cloud.Ready(ctx, id)
	if err != nil || account != "demo.root" || endpoint != "https://qdrant-test.example" {
		t.Fatal(err, endpoint)
	}
}
