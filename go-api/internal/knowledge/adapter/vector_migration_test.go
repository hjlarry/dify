package adapter

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestVerifyBeforePrune(t *testing.T) {
	k := domain.Index{Backend: "qdrant", Tenant: "workspace", Dataset: "d", Collection: "shared"}
	point := func(id any, group, node string) fields {
		return fields{"id": id, "payload": fields{"group_id": group, "metadata": fields{"dataset_id": group, "doc_id": node}}}
	}
	fresh := point(qdrantPointID("d", "new"), "d", "new")
	for _, tc := range []struct {
		name   string
		second []fields
		ok     bool
	}{
		{"complete", []fields{fresh}, true},
		{"missing", []fields{}, false},
		{"foreign", []fields{point(2, "foreign", "n"), fresh}, false},
		{"duplicate", []fields{fresh, fresh}, false},
		{"wrong metadata", []fields{point(qdrantPointID("d", "new"), "d", "other")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deletes atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req fields
				if json.NewDecoder(r.Body).Decode(&req) != nil {
					t.Error("invalid JSON")
					return
				}
				filter, _ := json.Marshal(req["filter"])
				if !strings.Contains(string(filter), `"key":"group_id","match":{"value":"d"}`) {
					t.Error("missing dataset constraint")
				}
				var result any
				switch r.URL.Path {
				case "/collections/shared/points/scroll":
					if req["offset"] == nil {
						result = fields{"points": []fields{point(1, "d", "stale")}, "next_page_offset": 12}
					} else {
						if req["offset"] != float64(12) {
							t.Error("lost cursor")
						}
						result = fields{"points": tc.second}
					}
				case "/collections/shared/points/delete":
					if !strings.Contains(string(filter), `"has_id":[1]`) || r.URL.Query().Get("wait") != "true" {
						t.Error(string(filter))
					}
					deletes.Add(1)
					result = fields{"status": "completed"}
				default:
					t.Error(r.URL)
				}
				_ = json.NewEncoder(w).Encode(fields{"status": "ok", "result": result})
			}))
			defer api.Close()
			client := Qdrant{Endpoint: domain.VectorEndpoint{URL: api.URL}}
			err := client.VerifyAndPrune(t.Context(), k, []string{"new"})
			if (err == nil) != tc.ok || (deletes.Load() == 1) != tc.ok {
				t.Fatal(err, deletes.Load())
			}
		})
	}
}
