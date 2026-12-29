package workflow_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	data "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

func executionHost(t *testing.T) (*consoletest.Console, *workflow.Service) {
	t.Helper()
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path == "dispatch/rerank/invoke" {
			data := c.Body["data"].(engine.Fields)
			if data["query"] != "workflow" || data["model"] != "rank" || len(data["docs"].([]any)) != 2 {
				t.Error("incorrect ranking input")
				http.Error(w, "unexpected ranking request", 400)
				return
			}
			index := 0
			if strings.Contains(data["docs"].([]any)[1].(string), "file-preview") {
				index = 1
			}
			mock.Send(w, engine.Fields{"docs": []engine.Fields{{"index": index, "score": 0.94}, {"index": 1 - index, "score": 0.85}}})
			return
		}
		if !mock.Models(w, c, engine.Fields{"model": "rank", "model_type": "rerank", "fetch_from": "predefined-model"}) {
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	return workflowtest.Host(t, d.URL, mock.Key)
}

func runRequest(t *testing.T, c *consoletest.Console, graph string) workflow.Request {
	t.Helper()
	return workflowtest.Request(t, c, graph)
}

func executeJob(t *testing.T, s *workflow.Service, e domain.Execution) domain.Run {
	t.Helper()
	ctx := t.Context()
	worker := s.Worker()
	worker.Prepare = (&workflow.Service{Runs: s.Runs, Providers: s.Providers, Client: s.Client, Knowledge: s.Knowledge, Runtime: s.Runtime, Forms: s.Forms}).Prepare
	if ok, err := worker.RunOnce(ctx, e.Owner.Run); !ok || err != nil {
		t.Fatal(ok, err)
	}
	row, err := s.Runs.Get(ctx, e.Owner.Principal(), e.Owner.Run)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func TestWorkflowExecutionHost(t *testing.T) {
	c, s := executionHost(t)
	ctx := t.Context()
	graph := `{"nodes":[{"id":"s","data":{"type":"start","variables":[{"variable":"n","type":"number","required":true},{"variable":"b","type":"checkbox"}]}},{"id":"end","data":{"type":"end","outputs":[{"variable":"source","value_selector":["sys","workflow_id"]},{"variable":"who","value_selector":["sys","user_id"]},{"variable":"actor","value_selector":["env","mark"]},{"variable":"n","value_selector":["s","n"]},{"variable":"b","value_selector":["s","b"]}]}}],"edges":[{"source":"s","target":"end"}]}`
	req := runRequest(t, c, graph)
	if _, err := s.Submit(ctx, req); err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatal(err)
	}
	req.Inputs = engine.Fields{"n": "12", "b": "true", "sys.user_id": "spoof", "extra": "drop"}
	pgtest.Exec(t, c.Storage.PG, `UPDATE workflows SET environment_variables='{"mark":{"name":"mark","value":"original-env","value_type":"string"}}' WHERE app_id=$1`, req.Target.App)
	e, err := s.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(e.Inputs, []byte("original-env")) || bytes.Contains(e.Inputs, []byte("spoof")) || bytes.Contains(e.Inputs, []byte("drop")) || !bytes.Contains(e.Inputs, []byte(`"sys.user_id":"visitor"`)) {
		t.Fatal(string(e.Inputs))
	}
	pool := c.Storage.PG
	next := uuid.NewString()
	pgtest.Exec(t, pool, `INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES ($1,$2,$3,$4,'workflow','new',$5,'{}',now())`, next, c.Tenant, e.Owner.App, c.Account, graph)
	pgtest.Exec(t, pool, "UPDATE apps SET workflow_id=$1 WHERE id=$2", next, e.Owner.App)
	row := executeJob(t, s, e)
	var out engine.Fields
	if row.Status != "succeeded" || row.Version != "original" || row.Owner != e.Owner || json.Unmarshal(row.Outputs, &out) != nil || out["source"] != e.Owner.Workflow || out["who"] != "visitor" || out["actor"] != "original-env" || out["n"] != float64(12) || out["b"] != true {
		t.Fatal(row.Status, row.Error, string(row.Outputs))
	}
	req.Target.Workflow = e.Owner.Workflow
	pinned, err := s.Build(ctx, req)
	if err != nil || pinned.Owner.Workflow != e.Owner.Workflow {
		t.Fatal(pinned.Owner, err)
	}
	req.Origin = "web-app"
	current, err := s.Build(ctx, req)
	if err != nil || current.Owner.Workflow != next {
		t.Fatal(current.Owner, err)
	}
	req.Origin = "service-api"
	req.Target.Workflow = ""
	pgtest.Exec(t, pool, `UPDATE workflows SET graph='{"nodes":[{"id":"t","data":{"type":"tool","credential_source":"end_user"}}]}' WHERE id=$1`, next)
	for _, origin := range []string{"service-api", "openapi"} {
		req.Origin = origin
		if _, err := s.Build(ctx, req); !errors.Is(err, identity.ErrAppAuth) {
			t.Fatal(origin, err)
		}
	}
}

func TestExecutionAdmittedUploads(t *testing.T) {
	c, s := executionHost(t)
	ctx := t.Context()
	create := func(name string) data.Upload {
		u, err := s.Knowledge.Files.Save(ctx, data.Scope{Tenant: c.Tenant, Account: c.Account}, data.FileInput{Name: name, Media: "text/plain", Data: []byte("hello")}, false)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	author, user := create("default.md"), create("user.md")
	req := runRequest(t, c, `{"nodes":[{"id":"s","data":{"type":"start","variables":[{"variable":"f","type":"file","default":{"transferMethod":"local_file","supportFileType":"document","uploadedId":"`+author.ID+`"}}]}},{"id":"e","data":{"type":"end","outputs":[{"variable":"files","value_selector":["sys","files"]},{"variable":"file","value_selector":["s","f"]}]}}],"edges":[{"source":"s","target":"e"}]}`)
	pgtest.Exec(t, c.Storage.PG, "UPDATE upload_files SET created_by=$1,created_by_role='end_user' WHERE id=$2", req.Target.User, user.ID)
	pgtest.Exec(t, c.Storage.PG, `UPDATE workflows SET features='{"file_upload":{"enabled":true,"number_limits":1,"allowed_file_types":["document"],"allowed_file_upload_methods":["local_file"]}}' WHERE app_id=$1`, req.Target.App)
	ref := func(id string) engine.Fields {
		return workflow.LocalFileMapping(id, "md", "text/plain")
	}
	original := req.Origin
	req.Origin = "openapi"
	req.Files = []engine.Fields{workflow.LocalFileMapping(user.ID, "jpg", "image/jpeg")}
	if _, err := s.Build(ctx, req); err == nil {
		t.Fatal("accepted a mismatched file type")
	}
	req.Files = []engine.Fields{ref(user.ID)}
	if _, err := s.Build(ctx, req); err != nil {
		t.Fatal(err)
	}
	req.Origin = original
	req.Files = []engine.Fields{ref(author.ID)}
	if _, err := s.Submit(ctx, req); err == nil {
		t.Fatal("borrowed the author default")
	}
	req.Files = []engine.Fields{ref(user.ID), ref(user.ID)}
	if _, err := s.Submit(ctx, req); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatal(err)
	}
	req.Files = req.Files[:1]
	e, err := s.Submit(ctx, req)
	if err != nil || len(e.DefaultUploads) != 1 || e.DefaultUploads[0] != author.ID {
		t.Fatal(err, e.DefaultUploads)
	}
	row := executeJob(t, s, e)
	if row.Status != "succeeded" || !bytes.Contains(row.Outputs, []byte("default.md")) || !bytes.Contains(row.Outputs, []byte("user.md")) || bytes.Contains(row.Outputs, []byte("upload_files/")) || !bytes.Contains(row.Outputs, []byte("sign=")) {
		t.Fatal(row.Status, row.Error, string(row.Outputs))
	}
}
