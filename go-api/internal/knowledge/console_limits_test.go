package knowledge_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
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
