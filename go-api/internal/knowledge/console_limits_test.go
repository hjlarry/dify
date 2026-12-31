package knowledge_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type consolePlan struct {
	commercial.CommunityPorts
	vectors, uploads commercial.Quota
	plan             string
	decisions        int
}

func (p *consolePlan) Subscription(_ context.Context, _ string, _ bool) (commercial.TenantEntitlements, error) {
	p.decisions++
	return commercial.TenantEntitlements{BillingEnabled: true, Plan: p.plan, Quotas: map[string]commercial.Quota{"documents_upload_quota": p.uploads}}, nil
}
func (p *consolePlan) VectorSpace(context.Context, string, bool) (commercial.Quota, error) {
	return p.vectors, nil
}

func TestConsoleDocumentUploadLimit(t *testing.T) {
	c := setup(t)
	plan := &consolePlan{uploads: commercial.Quota{Size: 5, Limit: 5}}
	c.svc.Auth.Config.BillingEnabled = true
	c.svc.Auth.SaaS = plan
	for _, tc := range []struct {
		query, source string
		want          int
	}{
		{"?source=datasets", "", 403}, {"", "datasets", 403}, {"?source=", "datasets", 403},
		{"", "", 201}, {"?source=other", "datasets", 201},
	} {
		media, body := form(t, "note.txt", "hello", map[string]string{"source": tc.source})
		raw := c.Do("POST", "/console/api/files/upload"+tc.query, media, body, tc.want)
		if tc.want == 403 {
			var reply object
			if err := json.Unmarshal(raw, &reply); err != nil || reply["code"] != "forbidden" || reply["message"] != "The number of documents has reached the limit of your subscription." {
				t.Fatal(reply, err)
			}
		}
	}
	if plan.decisions != 3 {
		t.Fatal(plan.decisions)
	}
	var count int
	if err := c.Storage.PG.QueryRow(t.Context(), "SELECT count(*) FROM upload_files WHERE tenant_id=$1", c.Tenant).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	plan.uploads.Size = 4
	upload(t, c, "allowed.txt", "content")
	plan.uploads = commercial.Quota{Size: 5}
	upload(t, c, "unlimited.txt", "content")
}

func TestConsoleKnowledgeStorageLimits(t *testing.T) {
	c := setup(t)
	key := c.key()
	ds := c.economy(key, "console limits")
	id := c.createText(key, ds, "Source", "original", nil)
	c.indexed(id)
	root := "datasets/" + ds + "/documents"
	doc := root + "/" + id
	segment := doc + "/segments/00000000-0000-0000-0000-000000000001"
	children := segment + "/child_chunks"
	plan := &consolePlan{vectors: commercial.Quota{Size: 3, Limit: 3}, plan: "sandbox"}
	c.svc.Auth.Config.BillingEnabled = true
	c.svc.Auth.SaaS = plan
	const storage = "The capacity of the knowledge storage space has reached the limit of your subscription."
	const paid = "To unlock this feature and elevate your Dify experience, please upgrade to a paid plan."
	deny := func(method, path, want string) {
		t.Helper()
		result := c.JSON(method, path, object{}, 403)
		if result["code"] != "forbidden" || result["message"] != want {
			t.Fatal(path, result)
		}
	}
	for _, path := range []string{"datasets/init", root, doc + "/segment", doc + "/segments/batch_import", children} {
		deny("POST", path, storage)
	}
	for _, path := range []string{root + "/status/enable/batch", doc + "/segment/enable", segment, children, children + "/00000000-0000-0000-0000-000000000002"} {
		deny("PATCH", path, storage)
	}
	c.JSON("GET", doc, nil, 200)
	c.JSON("GET", doc+"/segments", nil, 200)
	if plan.decisions != 0 {
		t.Fatal("unnecessary plan lookups", plan.decisions)
	}
	// Service clients have a separate admission contract.
	external := c.call(key, "POST", "/"+ds+"/documents/"+id+"/segments", object{}, 403)
	if external["message"] != "The capacity of the vector space has reached the limit of your subscription." {
		t.Fatal(external)
	}
	plan.vectors.Size = 2
	for _, path := range []string{doc + "/segment", doc + "/segments/batch_import", children} {
		deny("POST", path, paid)
	}
	plan.plan = "team"
	c.JSON("POST", doc+"/segment", object{"content": "visible"}, 200)
	// Retry is a separate recovery operation in the Console.
	plan.vectors.Size = 3
	pgtest.Exec(t, c.Storage.PG, "UPDATE documents SET indexing_status='error',error='failed',enabled=false WHERE id=$1", id)
	c.JSON("POST", "datasets/"+ds+"/retry", object{"document_ids": []string{id}}, 204)
}
