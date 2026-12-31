package nodes_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

const nativeSoul = `{"model":{"plugin_id":"langgenius/openai:1.2@release","model_provider":"langgenius/openai/openai","model":"chat","model_settings":{"temperature":0.25,"max_tokens":500,"stop":["end"],"response_format":{"type":"json_object"}}},"prompt":{"system_prompt":"You are a writer."}}`

func nativeInput(t *testing.T, images bool) (nodes.NativeRequest, nodes.ModelRuntime, *modelFileStore) {
	t.Helper()
	owner := agentOwner()
	scope := domain.AgentScope{Owner: owner, Node: "node", Execution: "exec", Continue: true}
	session := domain.AgentSession{Scope: scope, Agent: "agent", SnapshotID: "snapshot", Participant: "p", Binding: "binding", BackendRef: "private-binding", Config: nativeSoul}
	soul, err := domain.ParseAgentSoul(nativeSoul)
	if err != nil {
		t.Fatal(err)
	}
	pool := engine.NewPool("s")
	file := engine.File{Reference: "one", Type: "image", Filename: "a.png", MIMEType: "image/png", Extension: ".png", TransferMethod: "local_file"}
	prompt := "Review {{#s.text#}} {{#s.text#}} {{#sys.query#}}"
	if images {
		if pool.Set(engine.Selector{"sys", "files"}, []engine.File{file}) != nil || pool.Set(engine.Selector{"s", "photo"}, file) != nil {
			t.Fatal("files")
		}
		prompt += " {{#s.photo#}}"
	}
	if pool.Set(engine.Selector{"s", "text"}, "世界") != nil || pool.Set(engine.Selector{"sys", "query"}, "Hello") != nil {
		t.Fatal("pool")
	}
	inputs, err := (nodes.NativeJob{Prompt: prompt}).Context(pool)
	if err != nil {
		t.Fatal(err)
	}
	m := modelFixture{schema: engine.Fields{"model_properties": engine.Fields{"context_size": 8192}, "features": []string{"video", "tool-call", "vision"}}}
	files := &modelFileStore{}
	rt := m.runtime()
	rt.Files = files
	return nodes.NativeRequest{Session: session, Soul: soul, InvokeFrom: "service-api", Context: inputs}, rt, files
}

func TestNativeAgentRequest(t *testing.T) {
	in, models, files := nativeInput(t, false)
	req, err := in.Build(t.Context(), models)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	layers := req.Composition.Layers
	for _, l := range layers {
		names = append(names, l.Name)
	}
	if !slices.Equal(names, []string{"agent_soul_prompt", "workflow_node_job_prompt", "workflow_user_prompt", "execution_context", "history", "llm", "read_media"}) || len(files.loaded) > 0 || req.Key != "run:exec" {
		t.Fatal(names, req.Key)
	}
	if layers[2].Config["user"] != "Workflow context loaded for this run:\n- User query: Hello\n- Previous node outputs:\n  - s.text: 世界\nThe above workflow context is run-specific. Do not treat it as Agent Soul or persistent memory." {
		t.Fatal(layers[2])
	}
	if layers[3].Config["user_from"] != "account" || layers[3].Config["node_execution_id"] != "exec" || layers[5].Config["context_window_tokens"] != int64(8192) {
		t.Fatal(layers)
	}
	b, _ := json.Marshal(req)
	if strings.Contains(string(b), "private") || !strings.Contains(string(b), `"extra_body":{"response_format":{"type":"json_object"}}`) {
		t.Fatal("invalid credentials/settings boundary")
	}
	in, models, files = nativeInput(t, true)
	in.Attempt = 1
	in.Session.Snapshot = engine.Fields{"schema_version": 2, "layers": engine.Fields{}}
	req, err = in.Build(t.Context(), models)
	if err != nil || req.Key != "run:exec:retry-1" || req.Snapshot["schema_version"] != 2 || !slices.Equal(files.loaded, []string{"one"}) || req.Composition.Layers[2].Name != "user_prompt" {
		t.Fatal(err, req, files.loaded)
	}
	in.Soul.Knowledge.Sets = []engine.Fields{{"dataset_id": "unresolved"}}
	if _, err := in.Build(t.Context(), models); err == nil {
		t.Error("dropped knowledge scope")
	}
	in.Soul.Knowledge.Sets = nil
	in.Soul.Model.Plugin = "foreign/other"
	if _, err := in.Build(t.Context(), models); err == nil {
		t.Error("foreign provider")
	}
}

// spec: agent-v2-workflow-execution/apply-the-text-limit-independently-to-each-variable

func TestNativeTaskReferences(t *testing.T) {
	p := engine.NewPool("s")
	if err := p.Set(engine.Selector{"s", "text"}, strings.Repeat("文", 4001)); err != nil {
		t.Fatal(err)
	}
	for key, s := range map[string]string{"full": strings.Repeat("😀", 4000), "short": strings.Repeat("字", 500)} {
		if err := p.Set(engine.Selector{"s", key}, s); err != nil {
			t.Fatal(err)
		}
	}
	j := nodes.NativeJob{Prompt: "[\u00a7node_output:s.text:Chapter\u00a7] {{#s.text#}} {{#s.full#}} {{#s.short#}}"}
	context, err := j.Context(p)
	if err != nil || context.Job != "Chapter {{#s.text#}} {{#s.full#}} {{#s.short#}}" ||
		strings.Count(context.User, "😀") != 4000 || strings.Count(context.User, "字") != 500 ||
		len(context.Truncations) != 1 || context.Truncations[0]["original_characters"] != 4001 ||
		strings.Count(context.User, "文") != 4000 || strings.Count(context.User, "...[truncated]") != 1 {
		t.Fatal(err, context.Truncations, context.Job)
	}
	var stale nodes.NativeJob
	if json.Unmarshal([]byte(`{"workflow_prompt":"no previous values","previous_node_output_refs":[{"selector":["missing","a"]}]}`), &stale) != nil {
		t.Fatal("fixture")
	}
	current, err := stale.Context(p)
	if err != nil || current.User != "Use the current workflow context." {
		t.Fatal(err, current)
	}
	stale.Prompt = ""
	if _, err = stale.Context(p); err == nil {
		t.Fatal("missing previous ref")
	}
}

func appInput(t *testing.T) (nodes.NativeRequest, nodes.ModelRuntime, nodes.AppPrompt) {
	t.Helper()
	r, models, _ := nativeInput(t, false)
	o := domain.RunOwner{Tenant: uuid.NewString(), App: uuid.NewString(), Conversation: uuid.NewString(), User: uuid.NewString(), Role: "end-user", Mode: "agent"}
	models.Client.(*modelFixture).tenant = o.Tenant
	r.Session.Scope = domain.AgentScope{Owner: o, AppAgent: uuid.NewString(), AppVersion: uuid.NewString(), Message: uuid.NewString(), Task: uuid.NewString()}
	r.Session.SnapshotID, r.Session.Agent, r.Session.Participant = r.Session.Scope.AppVersion, r.Session.Scope.AppAgent, uuid.NewString()
	r.Session.Binding = ""
	r.Trace = "trace"
	r.Soul.AppVariables = []domain.AgentVariable{{Name: "name"}, {Name: "enabled"}, {Name: "num"}, {Name: "empty"}}
	p := nodes.AppPrompt{Query: "Hello", Inputs: engine.Fields{"name": "a&中", "enabled": false, "num": 0, "empty": "", "private": true}, Files: []engine.File{
		{Reference: uuid.NewString(), Filename: "a.txt", TransferMethod: "local_file", Type: "document"},
		{Reference: uuid.NewString(), Filename: "photo.png", Extension: ".png", MIMEType: "image/png", TransferMethod: "local_file", Type: "image"},
		{RemoteURL: "https://example.com/audio", TransferMethod: "remote_url", Type: "audio"},
	}}
	return r, models, p
}

func TestNativeAppRequest(t *testing.T) {
	r, models, p := appInput(t)
	o := r.Session.Scope.Owner
	req, err := r.BuildApp(t.Context(), models, p)
	if err != nil {
		t.Fatal(err)
	}
	layers := req.Composition.Layers
	if len(layers) != 6 || layers[1].Name != "agent_app_user_prompt" || layers[2].Name != "execution_context" || layers[3].Name != "history" || req.Key != r.Session.Scope.Message || req.Metadata["conversation_id"] != o.Conversation || req.ToolLimits != nil {
		t.Fatal(req)
	}
	if layers[1].Config["text"] != "App inputs for this run:\n- name: \"a&中\"\n- enabled: false\n- num: 0\nThe above app inputs are run-specific. Do not treat them as Agent Soul or persistent memory.\n\nHello" {
		t.Fatal(layers[1])
	}
	id := layers[2].Config
	if id["user_from"] != "end-user" || id["agent_mode"] != "agent_app" || id["agent_config_version_id"] != r.Session.SnapshotID || id["trace_id"] != "trace" || id["workflow_id"] != nil {
		t.Fatal(id)
	}
	parts := layers[1].Config["files"].([]any)
	if len(parts) != 3 || parts[0].(engine.Fields)["reference"] != engine.FileReference(p.Files[0].Reference) || parts[1].(engine.Fields)["delivery"] != "multimodal" || parts[2].(engine.Fields)["url"] != "https://example.com/audio" {
		t.Fatal(parts)
	}
	r.Soul.Temporary = true
	r.Resources.Delegation = &domain.AgentLayer{Name: "delegate"}
	req, err = r.BuildApp(t.Context(), models, p)
	if err != nil {
		t.Fatal(err)
	}
	parts = req.Composition.Layers[1].Config["files"].([]any)
	if len(parts) != 4 || parts[2].(engine.Fields)["reference"] != engine.FileReference(p.Files[1].Reference) {
		t.Fatal(parts)
	}
	r.Session.Scope.AppVersion = uuid.NewString()
	if _, err := r.BuildApp(t.Context(), models, p); err == nil {
		t.Fatal("wrong config")
	}
}

// spec: agent-v2-conversation-runtime/offer-vision-uploads-to-a-delegating-parent
func TestNativeDelegatingVision(t *testing.T) {
	for _, temporary := range []bool{false, true} {
		r, models, p := appInput(t)
		p.Detail = "low"
		first, second := p.Files[1], p.Files[1]
		second.Reference = engine.FileReference(uuid.NewString())
		second.Filename = "second.png"
		p.Files = []engine.File{first, second}
		r.Soul.Temporary = temporary
		if !temporary {
			r.Soul.Calls = []map[string]any{{"kind": "dify", "agent_id": uuid.NewString()}}
		}
		r.Resources.Delegation = &domain.AgentLayer{Name: "agent_call"}
		req, err := r.BuildApp(t.Context(), models, p)
		if err != nil {
			t.Fatal(err)
		}
		for _, layer := range req.Composition.Layers {
			if layer.Name == "knowledge_fs" {
				t.Fatal("unexpected KnowledgeFS dependency")
			}
		}
		parts := req.Composition.Layers[1].Config["files"].([]any)
		if len(parts) != 4 {
			t.Fatal("expected content and reference for each image", len(parts))
		}
		for i, file := range p.Files {
			media, handle := parts[2*i].(engine.Fields), parts[2*i+1].(engine.Fields)
			if media["delivery"] != "multimodal" || media["base64_data"] != "aW1hZ2U=" || media["detail"] != "low" || media["filename"] != file.Filename {
				t.Fatal(media)
			}
			if handle["delivery"] != "download" || handle["filename"] != file.Filename || handle["reference"] != engine.FileReference(file.RelatedID()) || handle["transfer_method"] != "local_file" {
				t.Fatal(handle)
			}
		}
	}
}
