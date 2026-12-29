package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func TestSpacePlans(t *testing.T) {
	p := domain.SpacePrincipal{Caller: domain.Caller{Tenant: "t", App: "a", User: "u", Role: "end-user"}, Channel: "agent"}
	b := domain.SpaceBinding{ID: "kb", Name: "Guide", Control: uuid.NewString()}
	denied := domain.SpaceBinding{ID: "revoked", Name: "Other", Control: uuid.NewString()}
	ref := domain.SpaceCitation{ID: "kfs_" + strings.Repeat("a", 32), Control: b.Control, Name: b.Name, Node: "node", Document: "d1", Hash: "hash"}
	image := uuid.NewString()
	var issued []domain.SpaceAccess
	issue := func(_ context.Context, a domain.SpaceAccess) (domain.SpaceGrant, error) {
		issued = append(issued, a)
		if a.Control != b.Control || a.SpacePrincipal != p {
			return domain.SpaceGrant{}, domain.ErrSpaceDenied
		}
		return domain.SpaceGrant{SpaceAccess: a, Space: "physical", Token: "ticket", Trace: "trace", Fingerprint: "scope"}, nil
	}
	grant := func(_ context.Context, principal domain.SpacePrincipal, id string) (domain.QueryImage, error) {
		if id != image || principal != p {
			return domain.QueryImage{}, domain.ErrSpaceDenied
		}
		return domain.QueryImage{Upload: id, Media: "image/jpeg", Grant: "private", Size: 420}, nil
	}
	for _, bad := range []string{"file:///invalid", "https://caller@example.org", "https://example.org?v=1"} {
		if _, err := usecase.NewSpaceGateway(bad, issue, grant); err == nil {
			t.Fatal(bad)
		}
	}
	g, err := usecase.NewSpaceGateway("https://host/api/", issue, grant)
	if err != nil {
		t.Fatal(err)
	}
	prepare := func(c domain.SpaceCommand, r *domain.SpaceCitation, vision bool) (domain.Object, error) {
		return g.Prepare(t.Context(), p, []domain.SpaceBinding{b, denied}, c, r, vision)
	}
	for _, tc := range []struct {
		name, operation, path, param string
		max                          int
	}{
		{"capabilities", "getSettings", "product-settings", "", 256 << 10},
		{"search", "retrieveEvidence", "retrieval-tests", "", 4 << 20},
		{"ls", "listKnowledgeFs", "fs/ls", "limit", 1 << 20},
		{"tree", "treeKnowledgeFs", "fs/tree", "depth", 1 << 20},
		{"find", "findKnowledgeFs", "fs/find", "nameContains", 1 << 20},
		{"grep", "grepKnowledgeFs", "fs/grep", "timeoutMs", 1 << 20},
		{"cat", "catKnowledgeFs", "fs/cat", "cursor", 1 << 20},
		{"stat", "statKnowledgeFs", "fs/stat", "path", 256 << 10},
		{"diff", "diffKnowledgeFs", "fs/diff", "oldPath", 1 << 20},
		{"open", "openNodeKnowledgeFs", "fs/open_node", "nodeId", 1 << 20},
		{"images", "getDocumentMultimodalManifest", "documents/d1/multimodal", "", 4 << 20},
		{"image", "getDocumentMultimodalAsset", "documents/d1/multimodal/x/asset", "expectedArtifactHash", 4 << 20},
	} {
		c := domain.SpaceCommand{ID: uuid.NewString(), Version: 1, Name: tc.name, Space: "Guide", Limit: 10, Depth: 2}
		var citation *domain.SpaceCitation
		switch tc.name {
		case "ls", "tree", "find", "grep", "cat", "stat":
			c.Path = "/knowledge/a"
			if tc.name == "cat" {
				c.Cursor = "after"
			}
			if tc.name == "find" || tc.name == "grep" {
				c.Query = "alpha"
			}
		case "diff":
			c.Old = "/knowledge/a"
			c.New = "/knowledge/b"
		case "images", "image", "open":
			c.Receipt = ref.ID
			citation = &ref
			if tc.name == "image" {
				c.Item = "x"
			}
		case "search":
			c.Query = "alpha"
			c.Images = []string{image}
		}
		plan, err := prepare(c, citation, true)
		if err != nil || plan["operation"] != tc.operation || plan["url"] != "https://host/api/knowledge-spaces/physical/"+tc.path || plan["max_response_bytes"] != tc.max {
			t.Fatal(tc, err, plan)
		}
		q := plan["query"].(map[string]string)
		if tc.param != "" && q[tc.param] == "" {
			t.Fatal(q)
		}
		headers := plan["headers"].(map[string]string)
		a := issued[len(issued)-1]
		if headers["Authorization"] != "Bearer ticket" || headers["X-Trace-Id"] != "trace" || a.Operation != tc.operation || a.Resource != "" && !strings.HasPrefix(tc.path, "documents/") {
			t.Fatal("scope mismatch")
		}
		if tc.name == "search" {
			raw, _ := json.Marshal(plan["payload"])
			if strings.Contains(string(raw), "private") || !strings.Contains(string(raw), image) || headers[domain.ImageGrantHeader] == "" || plan["method"] != "POST" {
				t.Fatal("invalid query image transport")
			}
		} else if plan["method"] != "GET" {
			t.Fatal(tc)
		}
	}
	c := domain.SpaceCommand{ID: uuid.NewString(), Version: 1, Name: "spaces", Limit: 10, Depth: 2}
	local, err := prepare(c, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	list := local["data"].(domain.Object)["spaces"].([]domain.Object)
	if list[0]["available"] != true || list[1]["available"] != false || local["response_kind"] != "local" {
		t.Fatal(list)
	}
	count := len(issued)
	c.Name, c.Item, c.Receipt, c.Space = "image", "x", ref.ID, "kb"
	if _, err := prepare(c, &ref, false); err == nil {
		t.Fatal("no image support")
	}
	ref.Control = denied.Control
	if _, err := prepare(c, &ref, true); err == nil {
		t.Fatal("foreign receipt")
	}
	c.Space = "hidden"
	if _, err := prepare(c, &ref, true); err == nil || len(issued) != count {
		t.Fatal("invalid request issued a grant")
	}
}
