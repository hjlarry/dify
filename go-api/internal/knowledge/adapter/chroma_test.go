package adapter

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestChromaScopedQuery(t *testing.T) {
	const path = "/api/v2/tenants/cluster/databases/records/collections"
	const id = "678d8ff0-6cea-43c5-b056-6648e4e46e48"
	meta := domain.VectorMetadata{Dataset: "own", Document: "allowed", Node: "point"}
	query := domain.VectorQuery{Vector: []float64{1, 0}, Documents: []string{"allowed"}, Threshold: .5, Limit: 2}
	for _, mode := range []string{"valid", "short", "null", "foreign", "wrong_database"} {
		t.Run(mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req fields
				user, pw, ok := r.BasicAuth()
				if !ok || user != "user" || pw != "local" || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&req) != nil {
					t.Error("bad Chroma request")
					return
				}
				switch r.URL.Path {
				case path:
					if req["name"] != "collection_a" || req["get_or_create"] != true {
						t.Error(req)
					}
					db := "records"
					if mode == "wrong_database" {
						db = "outside"
					}
					_ = json.NewEncoder(w).Encode(fields{"name": "collection_a", "id": id, "tenant": "cluster", "database": db})
				case path + "/" + id + "/query":
					where := fields{"$and": []any{fields{"dataset_id": "own"}, fields{"document_id": fields{"$in": []any{"allowed"}}}}}
					if !reflect.DeepEqual(req["where"], where) || req["n_results"] != 2.0 {
						t.Error(req)
					}
					m := meta
					distances := []any{.5}
					switch mode {
					case "short":
						distances = nil
					case "null":
						distances[0] = nil
					case "foreign":
						m.Dataset = "other"
					}
					_ = json.NewEncoder(w).Encode(fields{"ids": [][]string{{"point"}}, "documents": [][]string{{"item"}}, "metadatas": [][]domain.VectorMetadata{{m}}, "distances": [][]any{distances}})
				default:
					t.Error(r.URL)
				}
			}))
			defer srv.Close()
			addr := srv.Listener.Addr().(*net.TCPAddr)
			store := Chroma{Host: addr.IP.String(), Port: addr.Port, Database: "records", Tenant: "cluster", AuthProvider: "chromadb.auth.basic_authn.BasicAuthClientProvider", Credentials: "user:local"}
			k := domain.Index{Tenant: "app", Dataset: "own", Collection: "Collection_A", Backend: "chroma"}
			hits, err := store.Search(t.Context(), k, query)
			switch mode {
			case "short", "null":
				if !errors.Is(err, domain.ErrVectorStore) {
					t.Fatal(hits, err)
				}
			case "wrong_database":
				if !errors.Is(err, domain.ErrVectorRoute) {
					t.Fatal(hits, err)
				}
			case "foreign":
				if err != nil || len(hits) != 0 {
					t.Fatal(hits, err)
				}
			default:
				if err != nil || len(hits) != 1 || hits[0].Score != .5 || hits[0].Content != "item" || hits[0].Node != meta.Node {
					t.Fatal(hits, err)
				}
			}
		})
	}
}
