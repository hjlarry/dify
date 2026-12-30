package usecase

import (
	"encoding/json"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

const initialWebsite = `{"kind":"website_crawl","provider":"Fire-Crawl","name":"Wiki","crawl_options":{},"root_url":"https://Example.org","selection":[{"source_url":"https://Example.org/a///?lang=en#doc","page_id":"p"}]}`

func initialJob(t *testing.T, raw string) domain.InitialSource {
	t.Helper()
	var data domain.Object
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatal(err)
	}
	return domain.InitialSource{Command: "op", Payload: data, SpaceState: "active", Attempt: 1}
}

func TestInitialSourcePlan(t *testing.T) {
	j := initialJob(t, initialWebsite)
	p, err := prepareInitial(j)
	if err != nil || p.provider.Plugin != "langgenius/firecrawl_datasource" || p.syncPolicy()["mode"] != "interval" {
		t.Fatal(err)
	}
	src, err := p.source("credential", "conn")
	if err != nil {
		t.Fatal(err)
	}
	meta := src["metadata"].(domain.Object)
	if src["type"] != "web" || src["status"] != "disabled" || meta["preview"] != true || meta["providerId"] != "plugin-daemon-website" || meta["initialPreview"].(domain.Object)["canonicalSourceUrls"].([]any)[0] != "https://example.org/a?lang=en" {
		t.Fatal(src)
	}
	op, req, err := p.workflow()
	if err != nil || op != "importSelectedSourceCrawl" || req.Idempotency != "initial-website-source:op:crawl-import" || req.Payload.(domain.Object)["replaceExistingSelection"] != false {
		t.Fatal(op, req, err)
	}
	j.Payload["preview_job_id"] = "preview"
	p, err = prepareInitial(j)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = p.workflow(); err == nil {
		t.Fatal("preview needs fingerprint")
	}
	j.Payload["preview_configuration_fingerprint"] = "789da547c4848280b82eed766c2af7554adacee2ee2f349a4cccf5f0cb3c8a31"
	p, err = prepareInitial(j)
	if err != nil {
		t.Fatal(err)
	}
	op, req, err = p.workflow()
	if err != nil || op != "consumeNamespaceSourcePreview" || req.Payload.(domain.Object)["pageIds"].([]any)[0] != "p" {
		t.Fatal(op, req, err)
	}
	j.Payload["parameters"] = domain.Object{"changed": true}
	if _, err = prepareInitial(j); err == nil {
		t.Fatal("reused preview with altered parameters")
	}
}

func TestInitialConnectorPlan(t *testing.T) {
	for _, tc := range []struct{ kind, selection, provider string }{
		{"online_document", `{"workspaceId":"w","providerItemId":"a","pageId":"p","type":"doc"}`, "online-document"},
		{"online_drive", `{"id":"abc","providerItemId":"a","name":"file"}`, "online-drive"},
	} {
		j := initialJob(t, `{"kind":"`+tc.kind+`","pluginId":"vendor/drive","provider":"test","credentialId":"credential","datasource":"browse","name":"Drive","selection":[`+tc.selection+`],"sync_policy":"custom","custom_interval_seconds":3600}`)
		p, err := prepareInitial(j)
		if err != nil {
			t.Fatal(err)
		}
		src, err := p.source("credential", "conn")
		if err != nil || src["uri"] != "connector://conn" || src["metadata"].(domain.Object)["credentialId"] != nil || p.syncPolicy()["mode"] != "custom" {
			t.Fatal(src, err)
		}
		op, req, err := p.workflow()
		if err != nil || op != "importSourceWorkflow" || req.Idempotency != "initial-source:op:connector-import" {
			t.Fatal(op, req, err)
		}
		body := req.Payload.(domain.Object)
		if body["kind"] != tc.provider+"-import" || body["items"].([]any)[0].(domain.Object)["providerItemId"] != "a" {
			t.Fatal(body)
		}
	}
}
