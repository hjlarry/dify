package knowledge_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type external struct {
	probes atomic.Int32
	rotate func(context.Context) error
}

func (e *external) Check(ctx context.Context, s domain.ExternalSettings) error {
	if s.Key != "private-api-key" {
		return domain.Invalid("wrong credential")
	}
	if e.probes.Add(1) == 3 {
		return e.rotate(ctx)
	}
	return nil
}
func (e *external) Retrieve(_ context.Context, q domain.ExternalRequest) ([]domain.ExternalRecord, error) {
	if q.Settings.Key != "private-api-key" || q.KnowledgeID != "external" || q.Query != "费用" || q.Retrieval["top_k"] != 3.0 || q.Filters["logical_operator"] != "and" {
		return nil, errors.New("private-api-key")
	}
	score := 0.75
	return []domain.ExternalRecord{{Content: "人工费用", Score: &score, Metadata: object{"doc": 42}}}, nil
}

func TestExternalDatasetLifecycle(t *testing.T) {
	c := consoletest.New(t, config.Config{})
	gateway := new(external)
	gateway.rotate = func(ctx context.Context) error {
		_, err := c.Storage.PG.Exec(ctx, `UPDATE external_knowledge_apis SET settings=jsonb_set(settings::jsonb,'{api_key}','"rotated"')::text WHERE tenant_id=$1`, c.Tenant)
		return err
	}
	knowledge.Register(c.Mux, c.Storage, c.Auth, c.Required, knowledge.Dependencies{External: gateway})
	c.Start()
	c.Login()
	const base = "datasets/external-knowledge-api"
	settings := func(url, key string) object {
		return object{"name": "财务", "settings": object{"api_key": key, "endpoint": url}}
	}
	const origin = "https://kb.example/v1"
	template := c.JSON("POST", base, settings(origin, "private-api-key"), 201)
	id := template["id"].(string)
	endpoint := base + "/" + id
	if template["settings"].(object)["api_key"] != domain.HiddenKey {
		t.Fatal("not masked")
	}
	c.JSON("PATCH", endpoint, settings("https://elsewhere.example", domain.HiddenKey), 400)
	c.JSON("PATCH", endpoint, settings(origin, domain.HiddenKey), 200)
	c.JSON("PATCH", base+"/"+uuid.NewString(), settings(origin, "private-api-key"), 404)
	d := c.JSON("POST", "datasets/external", object{"name": "外部资源", "external_knowledge_id": "external", "external_knowledge_api_id": id, "external_retrieval_model": object{"top_k": 3}}, 201)
	if d["provider"] != "external" || d["external_knowledge_info"].(object)["external_knowledge_api_id"] != id {
		t.Fatal(d)
	}
	check := c.JSON("GET", endpoint+"/use-check", nil, 200)
	if check["is_using"] != true || check["count"] != 1.0 {
		t.Fatal(check)
	}
	hit := "datasets/" + d["id"].(string) + "/external-hit-testing"
	res := c.JSON("POST", hit, object{"query": "费用", "metadata_filtering_conditions": object{"logical_operator": "and"}}, 200)
	if res["records"].([]any)[0].(object)["content"] != "人工费用" {
		t.Fatal(res)
	}
	bad := c.JSON("POST", hit, object{"query": "failed"}, 500)
	var n int
	if err := c.Storage.PG.QueryRow(t.Context(), "SELECT count(*) FROM dataset_queries WHERE dataset_id=$1", d["id"]).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	b, _ := json.Marshal([]object{bad, d, res, c.JSON("GET", base, nil, 200), c.JSON("GET", endpoint, nil, 200)})
	if strings.Contains(string(b), "private-api-key") {
		t.Fatal("key disclosure")
	}
	c.JSON("PATCH", endpoint, settings(origin, domain.HiddenKey), 409)
	if gateway.probes.Load() != 3 {
		t.Fatal(gateway.probes.Load())
	}
	var key string
	if err := c.Storage.PG.QueryRow(t.Context(), "SELECT settings::jsonb->>'api_key' FROM external_knowledge_apis WHERE id=$1", id).Scan(&key); err != nil || key != "rotated" {
		t.Fatal("rotation lost", err)
	}
	foreign := uuid.NewString()
	pgtest.Exec(t, c.Storage.PG, "UPDATE external_knowledge_apis SET tenant_id=$2 WHERE id=$1", id, foreign)
	c.JSON("GET", endpoint, nil, 404)
	c.JSON("POST", "datasets/external", object{"name": "should rollback", "external_knowledge_id": "external", "external_knowledge_api_id": id}, 400)
	if c.JSON("GET", "datasets?include_all=true", nil, 200)["total"] != 1.0 {
		t.Fatal("failed binding persisted")
	}
	pgtest.Exec(t, c.Storage.PG, "UPDATE external_knowledge_apis SET tenant_id=$2 WHERE id=$1", id, c.Tenant)
	c.JSON("DELETE", "datasets/"+d["id"].(string), nil, 204)
	c.JSON("DELETE", endpoint, nil, 204)
	c.JSON("GET", endpoint, nil, 404)
}
