//go:build vectorinterop

package acceptance_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

// Only point these variables at the disposable CI services. Each case owns
// a random space and deletes its collection after exercising the API.
func TestKnowledgeFSNativeIndexes(t *testing.T) {
	for _, backend := range []string{"elasticsearch", "weaviate", "qdrant"} {
		t.Run(backend, func(t *testing.T) {
			host := os.Getenv("DIFY_TEST_" + strings.ToUpper(backend) + "_HOST")
			if host == "" {
				t.Fatal("missing isolated test server")
			}
			for _, kind := range []string{"dense", "visual", "graph-entity", "graph-relation", "fulltext-ci-v1", "database-fts@2"} {
				t.Run(kind, func(t *testing.T) {
					d := isolated(t, pgtest.Open(t), modelDaemon(t))
					d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
					d.env = append(d.env, "VECTOR_STORE="+backend, "INNER_API_KEY_FOR_PLUGIN=bridge",
						"ELASTICSEARCH_HOST="+host, "WEAVIATE_ENDPOINT=http://"+host+":8080", "QDRANT_URL=http://"+host+":6333")
					d.start("api")
					checkNativeIndex(t, d, backend, host, kind)
				})
			}
		})
	}
}

func checkNativeIndex(t *testing.T, d *deployment, backend, host, kind string) {
	s := domain.SpaceIndex{Tenant: uuid.NewString(), Space: uuid.NewString()}
	scope := object{"tenant_id": s.Tenant, "knowledge_space_id": s.Space}
	points := []domain.SpacePoint{}
	ids := []string{}
	add := func(text string, vector ...float64) {
		id := uuid.NewString()
		ids = append(ids, id)
		points = append(points, domain.SpacePoint{ID: id, Generation: uuid.NewString(), Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(text))), Text: text, Vector: vector})
	}
	path := "/inner/api/knowledge-fs/"
	switch kind {
	case "fulltext-ci-v1", "database-fts@2":
		path += "texts"
		scope["index_version"], s.IndexVersion = kind, kind
		if s.Raw() {
			for _, v := range []string{"Refund policy 如何申请退款", "refund refund refund 私人退款", "vacation 假期", "退货和付款条款"} {
				add(v)
			}
		} else {
			for _, v := range []string{"refund policy 退 款 规 则", "refund refund refund private 退 款", "vacation 假 期"} {
				add(v)
			}
		}
	default:
		path += "vectors"
		s.Kind, s.Dimension, s.VectorSpace = kind, 3, "integration-v1"
		scope["kind"], scope["dimension"], scope["vector_space_id"] = s.Kind, s.Dimension, s.VectorSpace
		add("", 3, 4, 0)
		add("", 1, 0, 0)
		points[1].Hash = strings.Repeat("b", 64)
	}
	cleanupNativeIndex(t, backend, host, s.Collections(true)[0])

	call := func(target object, op string, params object, status int) domain.SpaceIndexResult {
		t.Helper()
		params["scope"], params["operation"] = target, op
		if target["index_version"] == "database-fts@2" {
			params["text_format"] = "raw"
		}
		headers := map[string]string{"X-Inner-Api-Key": "bridge", "X-Knowledge-FS-Request-Id": uuid.NewString()}
		raw, _ := d.service("", "POST", path, params, status, headers)
		var result domain.SpaceIndexResult
		if status == 200 {
			if err := json.Unmarshal(raw, &result); err != nil || result.Points == nil || result.Matches == nil {
				t.Fatal(string(raw), err)
			}
		}
		return result
	}
	for range 2 {
		call(scope, "upsert", object{"points": points}, 200)
	}
	got := call(scope, "get", object{"ids": ids}, 200).Points
	checkNativePoints(t, s, ids, points, got)
	for field := range scope {
		other := maps.Clone(scope)
		other[field] = uuid.NewString()
		switch field {
		case "dimension":
			other[field] = 4
		case "kind":
			other[field] = "visual"
			if kind == "visual" {
				other[field] = "dense"
			}
		}
		if hits := call(other, "get", object{"ids": ids[:1]}, 200).Points; len(hits) != 0 {
			t.Fatal("unscoped get", field, hits)
		}
		if field == "tenant_id" && !s.Text() {
			call(other, "search", object{"ids": ids, "query_vector": []int{1, 0, 0}}, 503)
		}
	}
	search := func(allow []string, query string, limit int, want ...string) []domain.SpaceMatch {
		t.Helper()
		params := object{"ids": allow, "limit": limit}
		if s.Text() {
			params["query"] = query
		} else {
			params["query_vector"] = []int{1, 0, 0}
		}
		matches := call(scope, "search", params, 200).Matches
		actual := []string{}
		for _, m := range matches {
			actual = append(actual, m.ID)
			if s.Raw() && backend == "qdrant" {
				if m.Score != nil {
					t.Fatal("unexpected score", m)
				}
			} else if m.Score == nil || *m.Score <= 0 {
				t.Fatal("invalid score", m)
			}
		}
		if s.Text() {
			slices.Sort(actual)
			slices.Sort(want)
		}
		if !slices.Equal(actual, want) {
			t.Fatalf("query %q got %v, want %v", query, actual, want)
		}
		return matches
	}
	if !s.Text() {
		first := search(ids[:1], "", 1, ids[0])
		if math.Abs(*first[0].Score-0.6) > 1e-5 {
			t.Fatal(*first[0].Score)
		}
		search(ids, "", 2, ids[1], ids[0])
	} else {
		allow := []string{ids[0], ids[2]}
		search(allow, "refund", 1, ids[0])
		search(ids, "absentword", 32)
		if s.Raw() {
			search(allow, "退款", 1, ids[0])
			search(ids, "退款", 32, ids[0], ids[1])
			if backend == "weaviate" {
				search(ids, "退款 policy", 32, ids[0])
			}
		} else {
			search(allow, "退 款", 1, ids[0])
			search(ids, "refund vacation", 32)
			search(ids, "refund policy", 32, ids[0])
		}
	}
	for range 2 {
		call(scope, "delete", object{"ids": ids[:1]}, 200)
	}
	if left := call(scope, "get", object{"ids": ids[:2]}, 200).Points; len(left) != 1 || left[0].ID != ids[1] {
		t.Fatal(left)
	}
	search(ids[:1], "refund", 1)
}

func cleanupNativeIndex(t *testing.T, backend, host, name string) {
	endpoint := map[string]string{
		"qdrant":        ":6333/collections/" + name,
		"elasticsearch": ":9200/" + name,
		"weaviate":      ":8080/v1/schema/" + strings.ToUpper(name[:1]) + name[1:],
	}[backend]
	t.Cleanup(func() {
		req, err := http.NewRequest("DELETE", "http://"+host+endpoint, nil)
		if err != nil {
			t.Error(err)
			return
		}
		client := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		res, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		res.Body.Close()
		if res.StatusCode/100 != 2 && res.StatusCode != 404 {
			t.Error("collection cleanup", res.Status)
		}
	})
}

func checkNativePoints(t *testing.T, s domain.SpaceIndex, ids []string, points, got []domain.SpacePoint) {
	t.Helper()
	if len(got) != len(points) {
		t.Fatal(got)
	}
	norm := func(vector []float64) float64 {
		var length float64
		for _, x := range vector {
			length = math.Hypot(length, x)
		}
		return length
	}
	seen := map[string]bool{}
	for _, p := range got {
		i := slices.Index(ids, p.ID)
		if i < 0 || seen[p.ID] || !p.Valid(s) || p.Generation != points[i].Generation || p.Hash != points[i].Hash || p.Text != points[i].Text {
			t.Fatal("incorrect or duplicate point", p)
		}
		seen[p.ID] = true
		for j, x := range p.Vector {
			if math.Abs(x/norm(p.Vector)-points[i].Vector[j]/norm(points[i].Vector)) > 1e-5 {
				t.Fatal(p)
			}
		}
	}
}
