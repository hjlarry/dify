package domain

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAgentPublicationReferences(t *testing.T) {
	self, valid, deleted, missing, unknown := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	var c AgentComposer
	c.Config.Prompt.System = "[\u00a7agent:" + valid + ":known\u00a7][\u00a7agent:" + missing + ":lost\u00a7][\u00a7agent:untrusted:bad\u00a7]"
	for _, id := range []string{self, valid, deleted, unknown} {
		c.Config.Calls = append(c.Config.Calls, map[string]any{"agent_id": id, "kind": "dify"})
	}
	if ids := c.CallTargets(self); !slices.Equal(ids, []string{valid, deleted, unknown}) {
		t.Fatal(ids)
	}
	calls := map[string]CallObservation{valid: {Name: "OK"}, deleted: {Name: "private name", Reason: "deleted"}}
	issues := c.CallFindings(self, calls)
	if len(issues) != 5 || issues[0].ID != missing || issues[1].ID != "" || issues[2].Reason != "forbidden" || issues[3].ID != deleted || issues[4].Reason != "check_incomplete" {
		t.Fatal(issues)
	}
	report := CallReport{Source: self, Name: "source name", Maintainer: "owner", Findings: issues}
	status, body := report.Response(Filter{}, true)
	data, _ := json.Marshal(body)
	for _, secret := range []string{"source name", "private name", "owner", "untrusted", "agent_config"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("%s in %s", secret, data)
		}
	}
	if status != 503 || body["details"].(View)["retryable"] != true || !strings.Contains(string(data), "retry\"") {
		t.Fatal(body)
	}
	calls[unknown] = CallObservation{Reason: "unpublished"}
	report.Findings = c.CallFindings(self, calls)
	status, body = report.Response(Filter{Permitted: []string{self}}, true)
	data, _ = json.Marshal(body)
	if status != 400 || body["details"].(View)["retryable"] != false || !strings.Contains(string(data), "agent_config") || strings.Contains(string(data), "private name") {
		t.Fatal(body)
	}
	_, body = report.Response(Filter{Unrestricted: true}, false)
	data, _ = json.Marshal(body)
	if !strings.Contains(string(data), "private name") || !strings.Contains(string(data), "owner") {
		t.Fatal(body)
	}
}

func TestCallReportInlineFix(t *testing.T) {
	r := CallReport{Source: "source", Name: "Writer", Inline: true, Node: "writer", SourceVersion: "pin", Findings: []CallFinding{{ID: "child", Name: "private target", Reason: "unpublished"}}}
	status, body := r.Response(Filter{}, true)
	finding := body["details"].(View)["findings"].([]View)[0]
	fix := finding["fix"].(View)
	if status != 400 || finding["source_agent_name"] != "Writer" || finding["source_snapshot_id"] != "pin" || finding["node_id"] != "writer" || finding["can_edit"] != true || fix["node_id"] != "writer" || fix["kind"] != "workflow_node" || finding["reference"].(View)["name"] != nil {
		t.Fatal(finding)
	}
}

func TestWorkflowCallChecklistProjection(t *testing.T) {
	checks := CallChecklist{
		{Source: "masked", Name: "not visible", Maintainer: "hidden", Node: "a", Findings: []CallFinding{{ID: "child", Reason: "deleted", Name: "also hidden"}}},
		{Source: "visible", Name: "Editor", Maintainer: "user", Node: "b", Findings: []CallFinding{{Reason: "unpublished"}}},
		{Node: "c", Findings: []CallFinding{{Reason: "check_incomplete"}}},
	}
	body := checks.Project(Filter{Permitted: []string{"visible"}}, func(id string) bool {
		if id != "visible" {
			t.Fatal(id)
		}
		return true
	})
	rows := body["findings"].([]View)
	if body["status"] != "incomplete" || len(rows) != 3 || rows[0]["source_agent_name"] != nil || rows[0]["fix"].(View)["maintainer_id"] != nil || rows[0]["reference"].(View)["name"] != nil || rows[1]["fix"].(View)["agent_id"] != "visible" || rows[2]["fix"].(View)["kind"] != "retry" || rows[2]["source_agent_id"] != nil {
		t.Fatal(body)
	}
}
