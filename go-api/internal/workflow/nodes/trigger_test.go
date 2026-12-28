package nodes_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestTriggerPayloads(t *testing.T) {
	for _, media := range []string{"multipart/form-data", "application/octet-stream", "text/plain", "application/json"} {
		p, err := workflow.Compiler().Compile([]byte(fmt.Sprintf(`{"nodes":[{"id":"hook","data":{"type":"trigger-webhook","headers":[{"name":"X-account"},{"name":"missing"}],"params":[{"name":"q"},{"name":"title"}],"body":[{"name":"title","type":"string"}],"content_type":%q}}],"edges":[]}`, media)), "")
		if err != nil {
			t.Fatal(err)
		}
		body := engine.Fields{"title": "body", "raw": "body"}
		if media == "application/octet-stream" {
			body["raw"] = engine.Fields{"id": "upload"}
		}
		pool, err := workflow.NewRunPool(t.Context(), p, workflow.Bootstrap{Inputs: engine.Fields{"webhook_data": engine.Fields{"headers": engine.Fields{"x_ACCOUNT": "account"}, "query_params": engine.Fields{"q": "search", "title": "query"}, "body": body}}, System: engine.Fields{"workflow_id": "v1"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		node, _ := p.Node("hook")
		in := engine.Invocation{Node: node, Variables: pool}
		file := engine.File{Type: "document", TransferMethod: "local_file", Reference: "upload"}
		resolve := func(_ context.Context, m engine.Fields) (engine.File, error) {
			if m["id"] != "upload" {
				return engine.File{}, errors.New("wrong payload")
			}
			return file, nil
		}
		out, err := nodes.Trigger(resolve)(t.Context(), in, nil)
		if err != nil || out.Outputs["X_account"] != "account" || out.Outputs["missing"] != nil || out.Outputs["q"] != "search" || out.Outputs["sys.workflow_id"] != "v1" || len(out.Inputs) != 1 || !slices.Equal(out.Order, []string{"X_account", "missing", "q", "title", "_webhook_raw", "sys.workflow_id", "sys.files"}) {
			t.Fatal(media, err, out)
		}
		if media == "application/octet-stream" {
			if out.Outputs["title"] != file {
				t.Fatal(out)
			}
			if _, err := nodes.Trigger(nil)(t.Context(), in, nil); err == nil {
				t.Fatal("unresolved file")
			}
		} else if out.Outputs["title"] != "body" {
			t.Fatal(out)
		}
	}
}

func TestTriggerFormUpload(t *testing.T) {
	p, err := workflow.Compiler().Compile([]byte(`{"nodes":[{"id":"hook","data":{"type":"trigger-webhook","body":[{"name":"document","type":"file"}],"content_type":"multipart/form-data"}}],"edges":[]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	file := engine.File{Type: "document", TransferMethod: "local_file", Reference: "upload"}
	pool := engine.NewPool()
	if err := pool.Set(engine.Selector{"hook", "webhook_data"}, engine.Fields{"files": engine.Fields{"document": file}}); err != nil {
		t.Fatal(err)
	}
	n, _ := p.Node("hook")
	out, err := nodes.Trigger(nil)(t.Context(), engine.Invocation{Node: n, Variables: pool}, nil)
	if err != nil || out.Outputs["document"] != file {
		t.Fatal(err, out)
	}
}
