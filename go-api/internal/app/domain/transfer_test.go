package domain

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestDSLVersionAndModes(t *testing.T) {
	for version, want := range map[string]string{"0.7.0": "completed", "0.7": "completed", "0.7.1": "pending", "0.10.0": "pending", "1.0.0": "pending", "": "completed-with-warnings", "0.6.9": "completed-with-warnings"} {
		result := NewImport("")
		if err := result.CheckVersion(version, false); err != nil || result.Status != want {
			t.Fatal(version, result, err)
		}
		if want == "completed-with-warnings" && (len(result.Warnings) != 1 || result.Warnings[0]["code"] != "dsl_version_older") {
			t.Fatal(result)
		}
		if want == "pending" {
			confirmed := NewImport(result.ID)
			if err := confirmed.CheckVersion(version, true); err != nil || confirmed.Status != "completed" {
				t.Fatal(confirmed, err)
			}
		}
	}
	for _, mode := range []string{"completion", "pipeline", "unknown"} {
		doc := Document{App: Metadata{Name: "x", Mode: mode}}
		if doc.Prepare(ImportOptions{}, "tenant") == nil {
			t.Fatal(mode)
		}
	}
}

func TestDSLPortableFields(t *testing.T) {
	tenant, id := uuid.NewString(), uuid.NewString()
	makeDoc := func(secret bool) []byte {
		var inputs []any
		for _, data := range []map[string]any{
			{"type": "knowledge-retrieval", "dataset_ids": []any{id}},
			{"type": "tool", "credential_id": "credential", "test_credential_id": "test-key"},
			{"type": "agent", "agent_parameters": map[string]any{"tools": map[string]any{"value": []any{map[string]any{"credential_id": "tool-key"}}}}},
			{"type": "trigger-plugin", "subscription_id": "subscription-value"},
			{"type": "trigger-webhook", "webhook_url": "sensitive-url", "webhook_debug_url": "debug-url"},
			{"type": "trigger-schedule", "config": map[string]any{"timezone": "Asia/Shanghai"}},
		} {
			inputs = append(inputs, map[string]any{"data": data})
		}
		doc := Document{App: Metadata{Name: "Test", Mode: "workflow"}, Workflow: &WorkflowDocument{
			Graph: map[string]any{"nodes": inputs}, Environment: Variables{{Type: "secret", Name: "KEY", Value: "secret-value"}},
		}}
		doc.Portable(tenant, secret, true)
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		s := string(raw)
		for _, k := range []string{id, "subscription-value", "sensitive-url", "debug-url", "Asia/Shanghai"} {
			if strings.Contains(s, k) {
				t.Fatal(k)
			}
		}
		for _, k := range []string{"credential", "test-key", "tool-key", "secret-value"} {
			if strings.Contains(s, k) != secret {
				t.Fatal(k)
			}
		}
		return raw
	}
	for _, raw := range [][]byte{makeDoc(false), makeDoc(true)} {
		for _, target := range []string{tenant, uuid.NewString()} {
			var doc Document
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			if err := doc.Prepare(ImportOptions{}, target); err != nil {
				t.Fatal(err)
			}
			ids := doc.Workflow.nodes()[0]["dataset_ids"].([]string)
			if target == tenant && (len(ids) != 1 || ids[0] != id) || target != tenant && len(ids) != 0 {
				t.Fatal(ids)
			}
		}
	}
}

func TestPrepareWorkflowImport(t *testing.T) {
	var data map[string]any
	err := json.Unmarshal([]byte(`{"app":{"mode":"workflow"},"workflow":{"graph":{"nodes":[{"id":"s","data":{"type":"start","title":"Start","custom":true}},{"id":"e","data":{"type":"end","title":"Done"}}],"edges":[{"source":"s","target":"e"}]},"environment_variables":[{"id":"a","value_type":"secret","value":""},{"id":"b","value_type":"secret","value":""},{"id":"c","value_type":"secret","value":"explicit"},{"id":"d","value_type":"secret","value":""}]}}`), &data)
	if err != nil {
		t.Fatal(err)
	}
	existing := &WorkflowDocument{Environment: Variables{{ID: "a", Type: "secret"}, {ID: "b", Type: "string"}, {ID: "c", Type: "secret"}}}
	if got := PrepareWorkflowImport(data, "advanced-chat", existing); len(got) != 1 || got[0].Code != "mode_incompatible" {
		t.Fatal(got)
	}
	if got := PrepareWorkflowImport(data, "", existing); len(got) != 0 {
		t.Fatal(got)
	}
	workflow := obj(data["workflow"])
	vars := workflow["environment_variables"].([]any)
	for i, want := range []string{Mask, "", "explicit", ""} {
		if obj(vars[i])["value"] != want {
			t.Fatalf("unexpected secret replacement at %d", i)
		}
	}
	nodes := obj(workflow["graph"])["nodes"].([]any)
	start, end := obj(obj(nodes[0])["data"]), obj(obj(nodes[1])["data"])
	if start["variables"] == nil || start["custom"] != true || end["outputs"] == nil {
		t.Fatal(start, end)
	}
}
