package workflow_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	data "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	datasets "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func datasetPost(t *testing.T, c *consoletest.Console, key, path string, payload engine.Fields) engine.Fields {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), "POST", c.URL+"/v1/datasets"+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := c.Client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	var out engine.Fields
	if err != nil || res.StatusCode != 200 || json.Unmarshal(b, &out) != nil {
		t.Fatal(res.StatusCode, string(b), err)
	}
	return out
}

func TestWorkflowRetrievalAndCitations(t *testing.T) {
	c, s := executionHost(t)
	ctx := t.Context()
	c.JSON("POST", "workspaces/current/model-providers/"+mock.Provider+"/credentials", engine.Fields{"credentials": engine.Fields{"api_key": "rank-secret"}}, 201)
	key := c.JSON("POST", "datasets/api-keys", engine.Fields{}, 200)["token"].(string)
	ds := datasetPost(t, c, key, "", engine.Fields{"name": "Manual", "indexing_technique": "economy"})["id"].(string)
	doc := datasetPost(t, c, key, "/"+ds+"/document/create-by-text", engine.Fields{"name": "Guide", "text": "workflow"})["document"].(engine.Fields)["id"].(string)
	other := datasetPost(t, c, key, "", engine.Fields{"name": "Second", "indexing_technique": "economy"})["id"].(string)
	datasetPost(t, c, key, "/"+other+"/document/create-by-text", engine.Fields{"name": "More", "text": "workflow appendix"})
	worker := datasets.Worker{Service: s.Knowledge}
	for range 4 {
		if ok, err := worker.RunOnce(ctx); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	pg := c.Storage.PG
	var segment string
	if err := pg.QueryRow(ctx, "SELECT id::text FROM document_segments WHERE document_id=$1 AND status='completed'", doc).Scan(&segment); err != nil {
		t.Fatal(err)
	}
	file, err := s.Knowledge.Files.Save(ctx, data.Scope{Tenant: c.Tenant, Account: c.Account}, data.FileInput{Name: "guide.txt", Media: "text/plain", Data: []byte("workflow")}, false)
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, pg, `INSERT INTO segment_attachment_bindings(id,tenant_id,dataset_id,document_id,segment_id,attachment_id) VALUES(uuid_generate_v4(),$1,$2,$3,$4,$5)`, c.Tenant, ds, doc, segment, file.ID)
	pgtest.Exec(t, pg, "UPDATE document_segments SET content=$1 WHERE id=$2", "workflow /files/"+file.ID+"/file-preview?sign=old", segment)
	req := runRequest(t, c, `{"nodes":[{"id":"s","data":{"type":"start","variables":[{"variable":"query","type":"text-input","required":true}]}},
    {"id":"k","data":{"type":"knowledge-retrieval","dataset_ids":["`+ds+`","`+other+`"],"retrieval_mode":"multiple","query_variable_selector":["s","query"],"multiple_retrieval_config":{"top_k":1,"reranking_enable":true,"reranking_model":{"reranking_provider_name":"demo","reranking_model_name":"rank"}}}},
    {"id":"e","data":{"type":"end","outputs":[{"variable":"sources","value_selector":["k","result"]}]}}],"edges":[{"source":"s","target":"k"},{"source":"k","target":"e"}]}`)
	req.Inputs = engine.Fields{"query": "workflow"}
	e, err := s.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	row := executeJob(t, s, e)
	var result struct {
		Sources []struct {
			Title, Content string
			Metadata       engine.Fields
			Files          []engine.Fields
		}
	}
	if row.Status != "succeeded" || json.Unmarshal(row.Outputs, &result) != nil || len(result.Sources) != 1 {
		t.Fatal(row.Status, row.Error, string(row.Outputs))
	}
	src := result.Sources[0]
	if src.Title != "Guide" || src.Metadata["score"] != 0.94 || src.Metadata["document_id"] != doc || src.Metadata["dataset_id"] != ds || src.Metadata["segment_id"] != segment || src.Metadata["position"] != float64(1) || src.Metadata["retriever_from"] != "workflow" {
		t.Fatal(src.Metadata)
	}
	if !strings.Contains(src.Content, "?timestamp=") || strings.Contains(src.Content, "sign=old") || len(src.Files) != 1 || src.Files[0]["id"] != file.ID {
		t.Fatal(src.Content, src.Files)
	}
	var hits, logs int
	if err = pg.QueryRow(ctx, `SELECT hit_count,(SELECT count(*) FROM dataset_queries WHERE source='app' AND source_app_id=$2 AND created_by=$3) FROM document_segments WHERE id=$1`, segment, e.Owner.App, e.Owner.User).Scan(&hits, &logs); err != nil || hits != 1 || logs != 2 {
		t.Fatal(hits, logs, err)
	}
	frames, err := s.Runs.Events(ctx, e.Owner.Principal(), e.Owner.Run, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(frames)
	if bytes.Contains(raw, []byte("rank-secret")) || !bytes.Contains(raw, []byte(segment)) {
		t.Fatal("incorrect citation trace")
	}
}
