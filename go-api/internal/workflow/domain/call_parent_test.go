package domain

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAgentCallLaunchIdentity(t *testing.T) {
	const a = "12345678-0000-4000-8000-123456789abc"
	const b = "87654321-0000-4000-8000-123456789abc"
	s := AgentSession{Agent: uuid.NewString(), SnapshotID: uuid.NewString()}
	s.Scope = AgentScope{Owner: RunOwner{Tenant: uuid.NewString(), App: a, User: uuid.NewString(), Role: "end-user", Mode: "agent", Conversation: uuid.NewString()}, Message: b, Task: uuid.NewString(), AppAgent: s.Agent, AppVersion: s.SnapshotID}
	soul := AgentSoul{Calls: []map[string]any{{"kind": "dify", "agent_id": b}, {"kind": "dify", "agent_id": a}}, Temporary: true}
	p, err := NewCallParent(s, soul, "service-api", 0, []string{b, a, b})
	if err != nil || p.ID != p.Root || p.Message != b || p.Surface != "agent_app" || p.Config.Targets[0].ID != a || len(p.Config.Uploads) != 2 || *p.Config.Entry != "service-api" {
		t.Fatal(p, err)
	}
	// Dify 1.21.1 agent_app_call_root_id and AgentCallLaunchGateway._sign.
	token, err := CallCapability("call-key", p.ID)
	if err != nil || token != "b4efcf03-003c-53fe-abef-2fe2d61089af.58c5228f593f7bb284039c08d777fc0601aabc6014ed780f7292f95faf9fef45" {
		t.Fatal("different launch capability")
	}
	id, native, err := VerifyCallCapability("call-key", token, strings.ReplaceAll(b, "-", ""))
	if err != nil || id != p.ID || native != b {
		t.Fatal(err)
	}
	for _, bad := range [][3]string{{"", token, b}, {"wrong", token, b}, {"call-key", "", b}, {"call-key", token, "bad"}, {"call-key", strings.ToUpper(token), b}, {"call-key", token[:100] + "0", b}} {
		if id, _, err := VerifyCallCapability(bad[0], bad[1], bad[2]); err == nil || id != "" {
			t.Fatal("invalid capability")
		}
	}
	raw, _ := json.Marshal(AgentLogValue(map[string]any{"capability": token, "message": "capability=" + token}))
	if strings.Contains(string(raw), token) {
		t.Fatal("leaked capability")
	}
	s.Scope = AgentScope{Owner: RunOwner{Tenant: p.Tenant, App: a, User: p.User, Role: "account", Mode: "workflow", Run: a, Workflow: uuid.NewString()}, Node: "n", Execution: b}
	flow, err := NewCallParent(s, soul, "debugger", 0, nil)
	if err != nil || flow.Root != a || flow.ID != "f8b512e3-f69d-5b57-9bbb-24f7920ce5bf" || flow.Config.Entry != nil {
		t.Fatal(flow, err)
	}
	retry, err := NewCallParent(s, soul, "debugger", 1, nil)
	if err != nil || retry.ID == flow.ID || retry.Root != flow.Root {
		t.Fatal("attempt isolation")
	}
	s.Scope.Owner.Run = ""
	debug, err := NewCallParent(s, soul, "debugger", 1, nil)
	if err != nil || debug.Root != b || debug.ID != "cbcb87a2-4987-537d-8c37-b3804f93aab6" {
		t.Fatal(debug, err)
	}
	if _, err := NewCallParent(s, soul, "service-api", 1, nil); err == nil {
		t.Fatal("unbound run")
	}
	soul.Calls[0]["agent_id"] = a
	if _, err := NewCallParent(s, soul, "debugger", 1, nil); err == nil {
		t.Fatal("duplicate target")
	}
}

func TestAgentCandidateAliases(t *testing.T) {
	releases := []CallRelease{
		{Agent: "00000000-0000-4000-8000-00000000aaaa", Name: "Docs"},
		{Agent: "00000000-0000-4000-8000-00000001aaaa", Name: "docs"},
		{Agent: "00000000-0000-4000-8000-00000002aaaa", Name: "Docs (dify 0000aaaa)"},
	}
	releases[0].Soul.Skills = []AgentAsset{{Name: "research", Description: "guide"}, {Name: "missing", Missing: true}}
	layer, names := CallLayer("launch", false, releases)
	if names[releases[0].Agent] != "Docs (dify 0000aaaa #2)" || names[releases[1].Agent] != "docs (dify 0001aaaa)" || names[releases[2].Agent] != releases[2].Name {
		t.Fatal(names)
	}
	raw, _ := json.Marshal(layer.Config)
	if !strings.Contains(string(raw), "config:research") || strings.Contains(string(raw), "missing") {
		t.Fatal("skill projection")
	}
}
