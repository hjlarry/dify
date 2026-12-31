package domain

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestSpaceIndexOperation(t *testing.T) {
	const tenant = "abc12345-abcd-1234-5678-90abcdefabce"
	const space = "00000000-0000-0000-0000-000000000002"
	scope := Object{"tenant_id": strings.ToUpper(tenant), "knowledge_space_id": space, "vector_space_id": "数据库•🐚><", "kind": "graph-relation", "dimension": 2}
	input := Object{"operation": "search", "scope": scope, "ids": []string{tenant, space}, "query_vector": []int{1, 0}}
	check := func(text, valid bool) SpaceRequest {
		t.Helper()
		data, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		r, err := ParseSpaceRequest(data, text)
		if (err == nil) != valid {
			t.Fatal(text, valid, err)
		}
		return r
	}
	req := check(false, true)
	// Python collection names include ASCII escaping, normalized IDs and the
	// gateway's 56-character limit for the typed name.
	names := []string{"knowledgefs_v1_graph_relation_cce11cbebc338a63313570cc71", "knowledgefs_v1_cce11cbebc338a63313570cc713ca01ac2ff9455"}
	if req.Limit != 10 || req.Scope.Tenant != tenant || !slices.Equal(req.Scope.Collections(false), names) || !slices.Equal(req.Scope.Collections(true), names[:1]) {
		t.Fatal(req)
	}
	check(true, false)
	for _, v := range []any{nil, []any{}, []int{1}, []int{0, 0}, []float64{1, 1.01e10}, []any{"nan", 1}} {
		input["query_vector"] = v
		check(false, false)
	}
	point := Object{"id": tenant, "generation_id": space, "content_hash": strings.Repeat("a", 64), "vector": []int{0, 2}}
	input = Object{"operation": "upsert", "scope": scope, "points": []Object{point}}
	check(false, true)
	input["points"] = []Object{point, point}
	check(false, false)
	content := "Hello, 你好"
	hash := sha256.Sum256([]byte(content))
	point["text"] = content
	delete(point, "vector")
	input["points"] = []Object{point}
	delete(scope, "vector_space_id")
	delete(scope, "dimension")
	delete(scope, "kind")
	scope["index_version"] = "database-fts@2"
	input["text_format"] = "raw"
	check(true, false)
	point["content_hash"] = hex.EncodeToString(hash[:])
	if got := check(true, true).Scope.Collections(false); !slices.Equal(got, []string{"knowledgefs_v1_fts_a04bdfeb98a972f9835300946815cff9"}) {
		t.Fatal(got)
	}
	input = Object{"operation": "search", "scope": scope, "query": strings.Repeat("文", 16001), "ids": []string{space}}
	check(true, false)
	input["text_format"] = "raw"
	check(true, false)
	scope["index_version"] = "legacy"
	check(true, false)
	delete(input, "text_format")
	check(true, true)
	input["ids"] = []string{space, tenant, strings.ToUpper(tenant)}
	check(true, false)
	input["operation"] = "get"
	delete(input, "query")
	ids := make([]string, 65)
	for i := range ids {
		ids[i] = uuid.NewString()
	}
	input["ids"] = ids
	check(true, false)
	input["operation"] = "delete"
	check(true, true)
}

func TestSpaceIndexWindows(t *testing.T) {
	data := make([]byte, 0, (4*SpaceWindow+1)*16)
	var legacy []any
	for i := 0; i <= 4*SpaceWindow; i++ {
		id := uuid.New()
		data = append(data, id[:]...)
		legacy = append(legacy, id.String())
	}
	if _, ok := spaceIDs(legacy[:SpaceWindow+1], true); ok {
		t.Fatal("unpacked overflow")
	}
	if _, ok := spaceIDs(legacy[:SpaceWindow], true); !ok {
		t.Fatal("maximum window")
	}
	for _, n := range []int{1, SpaceWindow, SpaceWindow + 1, 4 * SpaceWindow, 4*SpaceWindow + 1} {
		packed := base64.StdEncoding.EncodeToString(data[:16*n])
		ids, ok := spaceIDs(packed, true)
		if ok != (n > SpaceWindow && n <= 4*SpaceWindow) || ok && (len(ids) != n || ids[n-1] != legacy[n-1]) {
			t.Fatal(n)
		}
		if _, ok = spaceIDs(packed, false); ok {
			t.Fatal("packed delete")
		}
		if _, ok = spaceIDs(packed+"\n", true); ok {
			t.Fatal("noncanonical")
		}
	}
	for _, bad := range [][]byte{data[:SpaceWindow*16+1], append(data[:SpaceWindow*16], data[:16]...)} {
		if _, ok := spaceIDs(base64.StdEncoding.EncodeToString(bad), true); ok {
			t.Fatal("misaligned or repeated ID")
		}
	}
}

func TestSpaceIndexPayloadBoundaries(t *testing.T) {
	id, other := uuid.NewString(), uuid.NewString()
	scope := Object{"tenant_id": id, "knowledge_space_id": other, "kind": "dense", "vector_space_id": "a", "dimension": 2}
	invalid := func(operation string, params Object) {
		t.Helper()
		params["scope"], params["operation"] = scope, operation
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = ParseSpaceRequest(raw, false); err != ErrSpaceIndex {
			t.Fatal(operation, params, err)
		}
	}
	for _, raw := range [][]byte{nil, []byte("{"), make([]byte, SpaceIndexBytes+1)} {
		if _, err := ParseSpaceRequest(raw, false); err != ErrSpaceIndex {
			t.Fatal(len(raw), err)
		}
	}
	ids := []string{id}
	invalid("delete", Object{"ids": true})
	invalid("get", Object{"ids": []string{"z" + id[1:]}})
	invalid("get", Object{"other": false, "ids": ids})
	invalid("other", Object{"ids": ids})
	invalid("upsert", Object{"points": make([]Object, 65)})
	invalid("upsert", Object{"points": []Object{{"id": id}}})
	invalid("upsert", Object{"points": []Object{}})
	invalid("search", Object{"ids": ids, "query_vector": []string{"0x1", "0"}})
	invalid("search", Object{"ids": ids, "query_vector": []string{"bad", "1"}})
	invalid("search", Object{"ids": ids, "query_vector": []any{nil, 1}})
	scope["kind"] = "other"
	invalid("delete", Object{"ids": ids})
	if got, ok := spaceVector([]any{true, false, "2.5"}); !ok || !slices.Equal(got, []float64{1, 0, 2.5}) {
		t.Fatal(got)
	}
	if (SpacePoint{ID: id, Generation: other, Hash: strings.Repeat("a", 64), Text: "  "}).Valid(SpaceIndex{IndexVersion: "legacy"}) {
		t.Fatal("blank text accepted")
	}
}

func TestSpaceIndexReservationKey(t *testing.T) {
	const a = "00000000-0000-0000-0000-000000000001"
	const b = "00000000-0000-0000-0000-000000000002"
	r := SpaceRequest{Points: []SpacePoint{{ID: b}, {ID: a}}}
	// The old reservation includes the default space after each JSON comma.
	sum := sha256.Sum256([]byte(`["00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000002"]`))
	key := hex.EncodeToString(sum[:])
	if r.BatchID() != key || r.Points[0].ID != b {
		t.Fatal("reservation changed input order")
	}
	slices.Reverse(r.Points)
	if r.BatchID() != key {
		t.Fatal("a retry would reserve quota twice")
	}
}
