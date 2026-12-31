package adapter

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func openSearchFixture(t *testing.T, srv *httptest.Server) OpenSearch {
	t.Helper()
	port, err := strconv.Atoi(strings.Split(srv.Listener.Addr().String(), ":")[1])
	if err != nil {
		t.Fatal(err)
	}
	return OpenSearch{Host: "127.0.0.1", Port: port, User: "local", Password: "test"}
}

func TestOpenSearchLegacyPages(t *testing.T) {
	var fail atomic.Bool
	var removed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pw, ok := r.BasicAuth()
		if !ok || user != "local" || pw != "test" {
			t.Error("missing HTTP authentication")
		}
		if r.URL.Path == "/_bulk" {
			var ack []fields
			dec := json.NewDecoder(r.Body)
			for {
				var record map[string]fields
				err := dec.Decode(&record)
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Error(err)
					return
				}
				op := record["delete"]
				if op["_index"] != "prior" || op["if_seq_no"] != 7.0 || op["if_primary_term"] != 3.0 || op["_id"] != "stale-1" && op["_id"] != "stale-2" {
					t.Error(op)
				}
				ack = append(ack, fields{"delete": fields{"status": 200, "_id": op["_id"]}})
				removed.Add(1)
			}
			_ = json.NewEncoder(w).Encode(fields{"items": ack})
			return
		}
		var req fields
		if r.URL.Path != "/prior/_search" || json.NewDecoder(r.Body).Decode(&req) != nil || req["track_total_hits"] != true || req["seq_no_primary_term"] != true {
			t.Error(req)
		}
		var hits []fields
		add := func(node, id string) {
			hits = append(hits, fields{"_index": "prior", "_id": id, "_seq_no": 7, "_primary_term": 3, "_source": fields{"metadata": fields{"dataset_id": "own", "doc_id": node}}})
		}
		if after := req["search_after"]; after == nil {
			for i := range 255 {
				add(fmt.Sprintf("keep-%03d", i), fmt.Sprintf("prior-%d", i))
			}
			add("stale", "stale-1")
		} else {
			if after.([]any)[0] != "keep-254" {
				t.Error(after)
			}
			add("stale", "stale-1")
			if !fail.Load() {
				add("stale", "stale-2")
			}
		}
		_ = json.NewEncoder(w).Encode(fields{"hits": fields{"total": fields{"relation": "eq", "value": 257}, "hits": hits}})
	}))
	defer srv.Close()
	v := openSearchFixture(t, srv)
	k := domain.Index{Backend: "opensearch", Tenant: "local", Collection: "Prior", Dataset: "own"}
	var ids []string
	for i := range 255 {
		ids = append(ids, fmt.Sprintf("keep-%03d", i))
	}
	fail.Store(true)
	if err := v.VerifyAndPrune(t.Context(), k, ids); !errors.Is(err, domain.ErrVectorStore) || removed.Load() != 0 {
		t.Fatal(err, removed.Load())
	}
	fail.Store(false)
	if err := v.VerifyAndPrune(t.Context(), k, ids); err != nil || removed.Load() != 2 {
		t.Fatal(err, removed.Load())
	}
}

func TestOpenSearchManagedSigning(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "local")
	t.Setenv("AWS_CONFIG_FILE", "/dev/null")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "/dev/null")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	for _, service := range []string{"es", "aoss"} {
		t.Run(service, func(t *testing.T) {
			var writes atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, err := io.ReadAll(r.Body)
				auth := r.Header.Get("Authorization")
				if err != nil || !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=fixture/") || !strings.Contains(auth, "/us-east-1/"+service+"/aws4_request") || r.Header.Get("X-Amz-Content-Sha256") != fmt.Sprintf("%x", sha256.Sum256(data)) {
					t.Error("bad managed signature scope")
				}
				switch r.URL.Path {
				case "/prior/_search":
					_, _ = fmt.Fprint(w, `{"hits":{"total":{"value":0,"relation":"eq"},"hits":[]}}`)
				case "/_bulk":
					writes.Add(1)
					var header map[string]fields
					if json.Unmarshal([]byte(strings.SplitN(string(data), "\n", 2)[0]), &header) != nil {
						t.Error(string(data))
					}
					if service == "aoss" {
						if header["index"]["_index"] != "prior" || header["index"]["_id"] != nil || r.URL.RawQuery != "" {
							t.Error(header, r.URL)
						}
						_, _ = fmt.Fprint(w, `{"items":[{"index":{"status":201,"_id":"assigned"}}]}`)
					} else {
						id, _ := header["create"]["_id"].(string)
						if len(id) != 32 || r.URL.Query().Get("refresh") != "wait_for" {
							t.Error(header, r.URL)
						}
						_, _ = fmt.Fprintf(w, `{"items":[{"create":{"status":201,"_id":%q}}]}`, id)
					}
				default:
					t.Error(r.URL)
				}
			}))
			defer srv.Close()
			v := openSearchFixture(t, srv)
			v.Secure, v.AuthMethod, v.AWSRegion, v.AWSService = true, "aws_managed_iam", "us-east-1", service
			ctx := t.Context()
			c, err := v.open(ctx, domain.Index{Tenant: "t", Backend: "opensearch", Dataset: "own", Collection: "Prior"})
			if err != nil {
				t.Fatal(err)
			}
			c.client.Transport = srv.Client().Transport
			p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: "node", Dataset: "own", Document: "doc"}, Content: "text", Vector: []float64{1, 0}}
			if err = c.write(ctx, []string{"node"}, []domain.Point{p}); err != nil || writes.Load() != 1 {
				t.Fatal(err, writes.Load())
			}
		})
	}
}
