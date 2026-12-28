package nodes_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestHumanInputFormDefinition(t *testing.T) {
	graph := `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"h","data":{"type":"human-input","title":"审核","form_content":"{{#s.name#}}：{{#$output.note#}} {{#$output.files#}}","timeout":2,"timeout_unit":"day","inputs":[{"type":"paragraph","output_variable_name":"note","default":{"type":"variable","selector":["s","name"]}},{"type":"select","output_variable_name":"pick","option_source":{"type":"variable","selector":["s","choices"]}},{"type":"file-list","output_variable_name":"files","allowed_file_types":["image"],"number_limits":1,"allowed_file_upload_methods":["local_file"]}],"user_actions":[{"id":"yes","title":"同意"}]}}],"edges":[{"source":"s","target":"h"}]}`
	p, err := workflow.Compiler().Compile([]byte(graph), "")
	if err != nil {
		t.Fatal(err)
	}
	n, _ := p.Node("h")
	pool := engine.NewPool("s")
	in := engine.Invocation{ID: "id", Node: n, Variables: pool}
	set := func(k string, x any) {
		t.Helper()
		if err := pool.Set(engine.Selector{"s", k}, x); err != nil {
			t.Fatal(err)
		}
	}
	set("name", "张三")
	set("choices", []string{"一", "二"})
	now := time.Date(2026, 12, 5, 8, 10, 0, 0, time.FixedZone("CST", 28800))
	d, deadline, err := nodes.RenderForm(in, now)
	if err != nil || deadline.Sub(now) != 48*time.Hour || d.Expiration != "2026-12-07T00:10:00" || d.Rendered != "张三：{{#$output.note#}} {{#$output.files#}}" || d.Defaults["note"] != "张三" || d.Actions[0].Style != "default" {
		t.Fatal(d, deadline, err)
	}
	set("choices", []string{"三"})
	if !slices.Equal(d.Inputs[1].Options.Value, []string{"一", "二"}) || d.Inputs[1].Options.Type != "constant" || len(d.Inputs[1].Options.Selector) != 0 {
		t.Fatal(d)
	}
	save, err := json.Marshal(d)
	if err != nil || !strings.Contains(string(save), `"allowed_file_extensions":[]`) || strings.Contains(string(save), "choices") {
		t.Fatal(string(save), err)
	}
	if err = json.Unmarshal(save, &d); err != nil {
		t.Fatal(err)
	}
	set("choices", "二")
	if _, _, err = nodes.RenderForm(in, now); !errors.Is(err, domain.ErrFormData) {
		t.Fatal(err)
	}
	resolve := func(_ context.Context, ref engine.Fields, author bool) (engine.File, error) {
		if author || ref["upload_file_id"] != "mine" {
			return engine.File{}, engine.ErrType
		}
		return engine.File{TransferMethod: ref["transfer_method"].(string), Type: "image", Filename: "original.png", Reference: "mine", URL: "sensitive-url"}, nil
	}
	ref := engine.Fields{"transfer_method": "local_file", "upload_file_id": "mine", "filename": "fake"}
	data := engine.Fields{"pick": "一", "note": true, "files": []any{ref}}
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"pick", "三"}, {"pick", false}, {"extra", "added"}, {"files", []any{ref, ref}}, {"files", []any{engine.Fields{"transfer_method": "tool_file", "upload_file_id": "mine"}}}, {"files", []any{engine.Fields{"transfer_method": "local_file", "upload_file_id": "other"}}}, {"files", []any{engine.Fields{"transfer_method": "remote_url", "upload_file_id": "mine"}}},
	} {
		old, ok := data[tc.name]
		data[tc.name] = tc.value
		if _, err = nodes.NormalizeSubmission(t.Context(), d, "yes", data, true, resolve); !errors.Is(err, domain.ErrFormData) {
			t.Fatal(tc, err)
		}
		if ok {
			data[tc.name] = old
		} else {
			delete(data, tc.name)
		}
	}
	if _, err = nodes.NormalizeSubmission(t.Context(), d, "yes", data, false, resolve); err == nil {
		t.Fatal("non-string paragraph outside service api")
	}
	if _, err = nodes.NormalizeSubmission(t.Context(), d, "__timeout", data, true, resolve); err == nil {
		t.Fatal("timeout action")
	}
	if _, err = nodes.NormalizeSubmission(t.Context(), d, "yes", nil, true, resolve); err == nil {
		t.Fatal("missing inputs")
	}
	submitted, err := nodes.NormalizeSubmission(t.Context(), d, "yes", data, true, resolve)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(submitted)
	if err != nil || strings.Contains(string(b), "sensitive-url") || strings.Contains(string(b), "fake") {
		t.Fatal(err, string(b))
	}
	var persisted engine.Fields
	if err = json.Unmarshal(b, &persisted); err != nil {
		t.Fatal(err)
	}
	row := domain.FormRecord{ID: "id", Node: "h", Action: "yes", Status: "submitted", Data: persisted, Definition: d}
	out, err := nodes.HumanInput(func(context.Context, engine.Invocation) (nodes.Form, error) { return nodes.RestoreForm(row) })(t.Context(), in, nil)
	if err != nil || out.Outputs["__rendered_content"].(engine.Value).Text() != "张三：True [1 files]" || out.Outputs["files"].(engine.Value).Kind() != engine.ArrayFile {
		t.Fatal(out, err)
	}
}

func TestHumanInputDisposition(t *testing.T) {
	now := time.Now()
	f := domain.FormRecord{Status: "waiting", Created: now, Expires: now.Add(time.Hour), Recipients: []domain.Recipient{
		{Kind: "console", Token: "account"}, {Kind: "backstage", Token: "internal"}, {Kind: "standalone_web_app", Token: "web"}, {Kind: "email_member", Token: "private"}, {Kind: "email_external", Token: "external"}, {Kind: "instant_message", Token: "im"}}}
	if token, ch := f.Disposition(false); token != "web" || !slices.Equal(ch, []string{"console", "email", "im"}) {
		t.Fatal(token, ch)
	}
	if token, ch := f.Disposition(true); token != "internal" || !slices.Equal(ch, []string{"email", "im", "web_app"}) {
		t.Fatal(token, ch)
	}
	f.Recipients = f.Recipients[:2]
	if token, _ := f.Disposition(false); token != "" {
		t.Fatal("internal token leaked")
	}
	if f.Active(now, time.Minute) != nil || !errors.Is(f.Active(now.Add(time.Minute), time.Minute), domain.ErrFormExpired) || !errors.Is(f.Active(f.Expires, 0), domain.ErrFormExpired) {
		t.Fatal("deadline")
	}
	f.Status = "submitted"
	if !errors.Is(f.Active(f.Expires, 0), domain.ErrFormSubmitted) {
		t.Fatal("submitted")
	}
}
