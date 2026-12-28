package nodes

import (
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func NativeScope(owner domain.RunOwner, in engine.Invocation) (domain.AgentScope, error) {
	cfg := struct {
		Continue   bool   `json:"continue_agent_session"`
		Generation string `json:"agent_session_generation"`
	}{Continue: true}
	if in.Node.Decode(&cfg) != nil || in.ID == "" || in.Node.ID == "" {
		return domain.AgentScope{}, domain.ErrAgentRequest
	}
	scope := domain.AgentScope{Owner: owner, Node: in.Node.ID, Execution: in.ID, Continue: cfg.Continue, Generation: cfg.Generation}
	var path []domain.AgentIteration
	for _, step := range in.Path() {
		switch step.Node.Type {
		case "tool":
			scope.ToolInvocation = step.InvocationID
			path = nil
		case "iteration":
			path = append(path, domain.AgentIteration{Node: step.Node.ID, Index: step.Index, Parallel: step.Node.Data()["is_parallel"] == true})
		case "loop":
		default:
			return domain.AgentScope{}, domain.ErrAgentRequest
		}
	}
	if scope.ToolInvocation == "" {
		scope.Branch = domain.AgentBranch(path, owner.Conversation != "")
	}
	return scope, nil
}
