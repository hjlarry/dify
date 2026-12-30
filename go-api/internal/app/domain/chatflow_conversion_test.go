package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestChatflowConversion(t *testing.T) {
	c := ClassicModel(classicInput(t, `"prompt_type":"simple","pre_prompt":"Use {{topic}} for {{other}}",
 "user_input_form":[{"text-input":{"variable":"topic","label":"Topic","default":"Ignored","required":true}}],
 "dataset_configs":{"retrieval_model":"multiple","top_k":4,"score_threshold":0.75,"score_threshold_enabled":false,"datasets":{"datasets":[{"dataset":{"enabled":true,"id":"ds"}},{"dataset":{"enabled":false,"id":"disabled"}}]}},
 "file_upload":{"enabled":true,"image":{"detail":"low"},"number_limits":2},
 "opening_statement":"Welcome","suggested_questions":["Hi"],"speech_to_text":{"enabled":true}`))
	obj(c["model"])["mode"] = "chat"
	before, _ := json.Marshal(c)
	d, err := c.ChatflowDraft()
	if err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(c)
	if string(before) != string(after) {
		t.Fatal("converted the source in place")
	}
	if _, err = InspectGraph(d.Graph, true); err != nil {
		t.Fatal(err)
	}
	var graph struct {
		Nodes []struct {
			ID   string
			Data map[string]any
		}
		Edges []map[string]string
	}
	if err = json.Unmarshal(d.Graph, &graph); err != nil {
		t.Fatal(err)
	}
	if len(graph.Nodes) != 4 || len(graph.Edges) != 3 {
		t.Fatal(string(d.Graph))
	}
	for i, id := range []string{"start", "knowledge_retrieval", "llm", "answer"} {
		if graph.Nodes[i].ID != id {
			t.Fatal(graph.Nodes[i])
		}
		if i == 0 {
			continue
		}
		prev := graph.Nodes[i-1].ID
		if !reflect.DeepEqual(graph.Edges[i-1], map[string]string{"id": prev + "-" + id, "source": prev, "target": id}) {
			t.Fatal(graph.Edges)
		}
	}
	input := obj(entries(graph.Nodes[0].Data["variables"])[0])
	if input["required"] != true || input["default"] != nil || input["variable"] != "topic" {
		t.Fatal(input)
	}
	k := graph.Nodes[1].Data
	if !reflect.DeepEqual(k["dataset_ids"], []any{"ds"}) || obj(k["multiple_retrieval_config"])["score_threshold"] != nil || !reflect.DeepEqual(k["query_variable_selector"], []any{"sys", "query"}) {
		t.Fatal(k)
	}
	llm := graph.Nodes[2].Data
	prompt := obj(entries(llm["prompt_template"])[0])
	txt := text(prompt["text"])
	if prompt["role"] != "user" || !strings.Contains(txt, "{{#context#}}") || !strings.HasSuffix(txt, "Use {{#start.topic#}} for {{other}}\n") || obj(obj(llm["vision"])["configs"])["detail"] != "low" {
		t.Fatal(llm)
	}
	var f View
	if err = json.Unmarshal(d.Features, &f); err != nil || f["opening_statement"] != "Welcome" || obj(f["speech_to_text"])["enabled"] != false || obj(obj(f["file_upload"])["image_config"])["detail"] != "low" {
		t.Fatal(string(d.Features), err)
	}
}

func TestChatflowConversionPrompts(t *testing.T) {
	c := ClassicModel(classicInput(t, `"prompt_type":"advanced","completion_prompt_config":{"prompt":{"text":"Ask {{#query#}}"},"conversation_histories_role":{"user_prefix":"U","assistant_prefix":"A"}},
 "agent_mode":{"enabled":true,"tools":[{"dataset":{"id":"kb","enabled":true}}]},"dataset_configs":{"retrieval_model":"single"}`))
	obj(c["model"])["mode"] = "completion"
	d, err := c.ChatflowDraft()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`"text":"Ask {{#sys.query#}}"`, `"role_prefix":{"assistant":"A","user":"U"}`, `"single_retrieval_config":{"model":`, `"dataset_ids":["kb"]`, `"stop":[]`} {
		if !strings.Contains(string(d.Graph), s) {
			t.Fatal(string(d.Graph))
		}
	}
	c["prompt_type"] = "simple"
	if _, err := c.ChatflowDraft(); err == nil {
		t.Fatal("empty simple prompt accepted")
	}
}

func TestChatflowLegacyInputs(t *testing.T) {
	c := ClassicModel(classicInput(t, `"prompt_type":"advanced","chat_prompt_config":{"prompt":[{"role":"system","text":"Use {{a}}"}]},
 "user_input_form":[{"text-input":{"variable":"a","label":"A","required":"true","max_length":"33"}}]`))
	model := obj(c["model"])
	model["mode"] = "chat"
	d, err := c.ChatflowDraft()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"required":true`, `"max_length":33`, `"role":"system","text":"Use {{#start.a#}}"`} {
		if !strings.Contains(string(d.Graph), want) {
			t.Fatal(string(d.Graph))
		}
	}
	for _, bad := range []any{nil, "stop", []any{0}} {
		model["completion_params"] = map[string]any{"stop": bad}
		if _, err = c.ChatflowDraft(); err == nil {
			t.Fatalf("invalid stop accepted: %v", bad)
		}
	}
}
