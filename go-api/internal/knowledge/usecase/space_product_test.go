package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type activeCutover struct{ SpaceCutovers }

func (activeCutover) SpaceReady(context.Context, string) (bool, error) { return true, nil }

func productService(t *testing.T) (*Service, ProductTarget, string) {
	t.Helper()
	remote := uuid.NewString()
	scope := ProductTarget{SpacePrincipal: domain.SpacePrincipal{Caller: domain.Caller{Tenant: uuid.NewString(), User: uuid.NewString(), Role: "account"}, Channel: "interactive"}, Control: uuid.NewString()}
	issue := func(ctx context.Context, a domain.SpaceAccess) (domain.SpaceGrant, error) {
		if !a.Product || a.Channel == "interactive" && len(a.Permissions) == 0 || a.User == "" || a.Control != scope.Control {
			return domain.SpaceGrant{}, domain.ErrSpaceDenied
		}
		return domain.SpaceGrant{SpaceAccess: a, Space: remote, Trace: "trace", Token: "signed"}, nil
	}
	gateway, err := NewSpaceGateway("https://knowledge.test", issue, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &Service{SpaceGate: &SpaceGate{Store: activeCutover{}}, Auth: &accounts.Console{Enterprise: commercial.CommunityPorts{}}, Spaces: gateway}, scope, remote
}

func TestProductEnvelopes(t *testing.T) {
	s, p, remote := productService(t)
	ctx := t.Context()
	var row domain.Object
	if err := json.Unmarshal([]byte(`{"items":[{"id":"s","name":"示例","knowledgeSpaceId":"space","status":"active","type":"connector","permissionScope":[],"metadata":{"userName":"A","nil":null},"version":1,"createdAt":"2026-05-01T00:00:00.000Z","updatedAt":"2026-05-01T00:00:00.123+00:00","uri":"connector://test","credentials":{"api_key":"not public"}}]}`), &row); err != nil {
		t.Fatal(err)
	}
	entry := row["items"].([]any)[0].(domain.Object)
	s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, _ domain.ProductCall) (any, error) {
		if g.Space != remote || !g.Product {
			t.Fatal("wrong grant")
		}
		return row, nil
	}
	list := func() (domain.Object, error) {
		return s.spaceJSON(ctx, p, "listSources", "", domain.ProductCall{}, "SourceListResponse")
	}
	if _, err := list(); !errors.Is(err, domain.ErrRetrieval) {
		t.Fatal("cross-space response", err)
	}
	entry["knowledgeSpaceId"] = remote
	got, err := list()
	if err != nil {
		t.Fatal(err)
	}
	first := productItems(got)[0].(domain.Object)
	if first["created_at"] != "2026-05-01T00:00:00Z" || first["updated_at"] != "2026-05-01T00:00:00.123000Z" || first["metadata"].(domain.Object)["userName"] != "A" || first["credentials"] != nil {
		t.Fatal(first)
	}
	entry["createdAt"] = "broken"
	if _, err = list(); !errors.Is(err, domain.ErrRetrieval) {
		t.Fatal(err)
	}
	if _, err = s.productGrant(ctx, p, "getSource", "../other"); !errors.Is(err, domain.ErrProductRequest) {
		t.Fatal(err)
	}
	p.Role, p.Channel = "dataset", "service"
	if g, err := s.productGrant(ctx, p, "getSource", "id"); err != nil || g.Channel != "service" || len(g.Permissions) != 0 {
		t.Fatal(err)
	}
}

func TestProductPublicFailures(t *testing.T) {
	failure := domain.Object{"code": "DOCUMENT_COMPILATION_FAILED", "category": "conflict", "message": "private", "retryPolicy": "manual", "traceId": "public-id"}
	env := domain.Object{"valid": false, "error": "raw", "failure": failure}
	v, err := productResponse("KnowledgeFSSourceCredentialTestResponse", env)
	if err != nil || v["error"] == "raw" || v["error"] == "private" || v["code"] != failure["code"] || v["failure"].(domain.Object)["traceId"] != "public-id" {
		t.Fatal(v, err)
	}
	env["error"] = []any{}
	if _, err = productResponse("KnowledgeFSSourceCredentialTestResponse", env); err == nil {
		t.Fatal("discarded invalid error")
	}
	delete(env, "error")
	env["valid"] = true
	if v, err = productResponse("KnowledgeFSSourceCredentialTestResponse", env); err != nil || v["failure"] != nil || v["error"] != nil || v["code"] != nil {
		t.Fatal(v, err)
	}
	failure["parameters"] = domain.Object{"privateKey": "private"}
	if _, err = productResponse("KnowledgeFSSourceCredentialTestResponse", env); err == nil {
		t.Fatal("unknown failure parameter")
	}
}

func TestProductSerialization(t *testing.T) {
	row := domain.Object{"type": "connector", "name": "a", "uri": "connector://abc", "connection_id": "c"}
	for range 2 {
		body, err := productPayload("SourceCreatePayload", row)
		if err != nil || body["connectionId"] != "c" || len(body["permissionScope"].([]any)) != 0 || len(body["metadata"].(domain.Object)) > 0 {
			t.Fatal(body, err)
		}
		if _, ok := body["status"]; ok {
			t.Fatal("unexpected null")
		}
		body["metadata"].(domain.Object)["foo"] = true
	}
	row["connectionId"] = "c"
	if _, err := productPayload("SourceCreatePayload", row); !errors.Is(err, domain.ErrProductRequest) {
		t.Fatal(err)
	}
}

func TestProductTimestamp(t *testing.T) {
	for input, want := range map[any]string{
		json.Number("1.2"): "1970-01-01T00:00:01.200000Z", "1640995200000": "2022-01-01T00:00:00Z", "2024-03-01": "2024-03-01T00:00:00",
		"2025-01-01T10:28:17.000Z": "2025-01-01T10:28:17Z", "2025-01-01T12:31:04.001+08:00": "2025-01-01T12:31:04.001000+08:00", true: "", "2024-13-01": "", "NaN": "",
	} {
		if got, ok := productTimestamp(input); got != want || ok != (want != "") {
			t.Error(input, got, ok)
		}
	}
}
