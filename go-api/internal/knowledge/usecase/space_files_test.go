package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestOpenSpaceFiles(t *testing.T) {
	tenant, actor, control, space := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	s := Service{Spaces: &SpaceGateway{}}
	issued := 0
	s.Spaces.issue = func(_ context.Context, a domain.SpaceAccess) (domain.SpaceGrant, error) {
		if !a.OpenFiles || a.User != actor || a.Tenant != tenant || a.Control != control || a.Operation != "treeKnowledgeFs" {
			t.Fatalf("grant: %+v", a)
		}
		issued++
		if issued > 1 {
			return domain.SpaceGrant{}, domain.ErrSpaceDenied
		}
		return domain.SpaceGrant{SpaceAccess: a, Space: space, Trace: "trace", Token: "once"}, nil
	}
	meta := domain.Object{"nodeId": domain.Object{"ANY_key": "preserve"}}
	s.ReadFiles = func(_ context.Context, g domain.SpaceGrant, q domain.SpaceFileQuery) (domain.Object, error) {
		if g.Space != space || q.Command != "tree" || q.Path != "/sources" {
			t.Fatalf("read: %+v", q)
		}
		return domain.Object{"path": "/sources", "truncated": true, "internal": true,
			"root": domain.Object{"kind": "directory", "name": "sources", "metadata": domain.Object{}, "path": "/sources", "children": []any{
				domain.Object{"path": "/sources/a", "kind": "resource", "metadata": meta, "name": "a", "resourceType": "source", "targetId": "id", "version": json.Number("1"), "ignored": true},
			}}}, nil
	}
	q := domain.SpaceFileQuery{Command: "tree", Path: "/sources"}
	result, err := s.OpenSpaceFiles(t.Context(), tenant, actor, control, q)
	if err != nil || result["has_more"] != false || result["truncated"] != true || result["internal"] != nil {
		t.Fatal(result, err)
	}
	item := result["root"].(domain.Object)["children"].([]any)[0]
	if !reflect.DeepEqual(item, domain.Object{"path": "/sources/a", "kind": "resource", "metadata": meta, "name": "a", "resource_type": "source", "target_id": "id", "version": json.Number("1"), "children": nil}) {
		t.Fatal(item)
	}
	if _, err = s.OpenSpaceFiles(t.Context(), tenant, actor, control, q); !errors.Is(err, domain.ErrSpaceDenied) || issued != 2 {
		t.Fatal("revoked", err)
	}
	q.Command = "open"
	if _, err = s.OpenSpaceFiles(t.Context(), tenant, actor, control, q); !errors.Is(err, domain.ErrSpaceDenied) || issued != 2 {
		t.Fatal("unsupported", err)
	}
}

func TestSpaceFileProductProjection(t *testing.T) {
	for _, tc := range []struct {
		cmd, payload string
		valid        bool
	}{
		{"cat", `{"path":"p","nextCursor":"","contentType":"text/plain","text":"x","truncated":false}`, true},
		{"grep", `{"path":"p","matches":[],"next_cursor":"c","truncated":true}`, true},
		{"ls", `{"path":"p","items":[],"nextCursor":"c","truncated":true}`, true},
		{"find", `{"path":"p","items":[],"nextCursor":"c","truncated":true}`, true},
		{"grep", `{"path":"p","matches":[{}],"truncated":false}`, false},
		{"tree", `{"path":"p","root":{"kind":"directory","metadata":{},"name":"n","path":"p","children":[{}]},"truncated":false}`, false},
		{"stat", `{"path":"p","targetId":"id","metadata":{},"resourceType":"source","version":0}`, false},
		{"diff", `{"oldPath":"p","newPath":"q","mode":"line","operations":[{"kind":"equal","text":"a"}],"stats":{"insert":0,"delete":0,"equal":1},"semantic":{"changes":[{"evidence":[1],"category":"c","summary":"s"}],"metadata":{},"summary":"s"}}`, false},
	} {
		var row domain.Object
		if err := json.Unmarshal([]byte(tc.payload), &row); err != nil {
			t.Fatal(err)
		}
		got, err := fileResponse(tc.cmd, row)
		if tc.valid && (err != nil || got["has_more"] != true || tc.cmd != "cat" && got["data"] == nil) || !tc.valid && !errors.Is(err, domain.ErrRetrieval) {
			t.Errorf("%s %v %v", tc.cmd, got, err)
		}
	}
}
