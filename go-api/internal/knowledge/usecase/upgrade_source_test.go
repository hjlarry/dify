package usecase

import (
	"context"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"testing"
)

func TestUpgradeSource(t *testing.T) {
	s, p, remote := productService(t)
	j := domain.UpgradeStep{Job: uuid.NewString(), Item: uuid.NewString(), Tenant: p.Tenant, Owner: p.User, Control: p.Control, SpaceState: "active", Source: initialJob(t, initialWebsite).Payload}
	command := "upgrade:" + j.Job + ":" + j.Item
	ref := "initial-website-source:" + command
	source, connection, workflow := uuid.NewString(), uuid.NewString(), uuid.NewString()
	row := initialEntry(remote)
	row["id"], row["connectionId"] = source, connection
	row["metadata"].(domain.Object)["clientRequestId"] = ref
	fail := true
	activated := 0
	s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
		switch g.Operation {
		case "listSources":
			return domain.Object{"items": []any{row}}, nil
		case "updateSource":
			body := c.Payload.(domain.Object)
			meta := body["metadata"].(domain.Object)
			if body["status"] != "active" || meta["preview"] != false || meta["upgradeJobId"] != command {
				t.Fatal(body)
			}
			activated++
			row["status"], row["version"] = "active", 2
			row["metadata"].(domain.Object)["preview"] = false
			return row, nil
		case "getSourceSyncPolicy":
			return nil, domain.SpaceRejection(404)
		case "updateSourceSyncPolicy":
			return domain.Object{"id": "p", "sourceId": source, "knowledgeSpaceId": remote, "mode": "interval", "enabled": true, "expectedSourceVersion": 2, "revision": 3, "createdAt": initialAt, "updatedAt": initialAt}, nil
		case "importSelectedSourceCrawl":
			if activated != 1 || c.Idempotency != ref+":crawl-import" {
				t.Fatal(activated, c.Idempotency)
			}
			if fail {
				return nil, domain.SpaceRejection(503)
			}
			run := initialRun(remote, "queued")
			run["id"], run["sourceId"] = workflow, source
			return run, nil
		}
		t.Fatal(g.Operation)
		return nil, nil
	}
	v := s.createUpgradeSource(t.Context(), j)
	if v.Warning == "" || v.Failure != "" || v.Source != source || v.Connection != connection || v.Workflow != "" {
		t.Fatal(v)
	}
	fail = false
	v = s.createUpgradeSource(t.Context(), j)
	if v.Warning != "" || v.Workflow != workflow || v.Connection != connection || v.Source != source {
		t.Fatal(v)
	}
	j.Source = domain.Object{"kind": "online_document"}
	if v = s.createUpgradeSource(t.Context(), j); v.Failure == "" {
		t.Fatal(v)
	}
	j.Item = ""
	if v = s.createUpgradeSource(t.Context(), j); v.Next != "submitting_documents" {
		t.Fatal(v)
	}
}
