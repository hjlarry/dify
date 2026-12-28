package domain

import "testing"

func TestNativeAgentSessionIsolation(t *testing.T) {
	path := []AgentIteration{{"分支🚀", 3, false}, {"x", 1, true}}
	if b := AgentBranch(path, false); b != "3ca1cc7e982f933ed1810444ea003e149fe5bacfa240e897612544f983e8a8ac" {
		t.Fatal(b)
	}
	if b := AgentBranch(path[:1], true); b != "" {
		t.Fatal(b)
	}
	branch := AgentBranch(path, true)
	if branch != "dbf791627f4d2e149ae8529537f04860812ec72982373b4f532a53a112a7b854" {
		t.Fatal(branch)
	}
	s := AgentScope{Owner: RunOwner{Run: "run", Conversation: "conv"}, Node: "node", Execution: "exec", Continue: true, Generation: "gen", Branch: branch}
	const key = "session:d34b6d034f7949e870175b33d00f25f17b6bbffd56779506d94db21094e14a44"
	if w := s.Workspace("binding"); w != (AgentWorkspace{"conversation", "conv", key}) {
		t.Fatal(w)
	}
	s.Continue = false
	if w := s.Workspace("binding"); w != (AgentWorkspace{"workflow_run", "run", key}) {
		t.Fatal(w)
	}
	s.Continue = true
	s.ToolInvocation = "tool"
	if w := s.Workspace("binding"); w != (AgentWorkspace{"workflow_run", "run", "workflow-tool:tool:node:binding"}) {
		t.Fatal(w)
	}
	s.ToolInvocation, s.Branch, s.Owner.Conversation = "", "", ""
	if w := s.Workspace("binding"); w != (AgentWorkspace{"workflow_run", "run", "node:binding"}) {
		t.Fatal(w)
	}
	s.Owner.Run = ""
	if w := s.Workspace("binding"); w.OwnerID != "exec" {
		t.Fatal(w)
	}
}
