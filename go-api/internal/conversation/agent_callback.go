package conversation

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// The execution context is sent back by the runtime. Build the entire
// expected tuple from trusted records before using any of its fields.
func (s *Service) childAccess(ctx context.Context, c domain.AgentCaller, id run.ChildIdentity) (domain.AgentAccess, error) {
	var a domain.AgentAccess
	child, err := s.Workflows.ChildAccess(ctx, c.Tenant, c.App, c.Conversation, id)
	if err != nil {
		return a, run.ErrAgentBinding
	}
	return matchChild(c, child)
}

func matchChild(c domain.AgentCaller, child *run.ChildAccess) (domain.AgentAccess, error) {
	var a domain.AgentAccess
	w, o := child.Work, child.Scope.Owner
	expected := domain.AgentCaller{Tenant: o.Tenant, User: o.User, Role: o.Role, App: o.App, Conversation: o.Conversation, Agent: child.Scope.AppAgent, Origin: w.ChildOrigin(), Snapshot: child.Scope.AppVersion}
	if v := child.Plan; v != nil {
		expected.Origin, expected.Snapshot = v.Origin, ""
		expected.Workflow, expected.Run = v.Workflow, w.Parent.WorkflowRun
		expected.Node, expected.Execution = v.Node, w.Parent.Execution
	}
	if child.Plan == nil && c.Kind == "snapshot" {
		expected.Kind = c.Kind
	}
	if expected != c {
		return a, run.ErrAgentBinding
	}
	a = domain.AgentAccess{Child: child, Soul: child.Soul, Caller: c, Participant: child.Participant, Execution: run.Execution{Owner: o, Task: w.ID, Message: w.ID, Origin: c.Origin}}
	return a, nil
}

func (s *Service) modelAccess(ctx context.Context, c domain.AgentModelCaller) (domain.AgentAccess, error) {
	if c.Snapshot != "" {
		a, err := s.Store.AgentAccess(ctx, c.AgentCaller)
		if !errors.Is(err, run.ErrAgentBinding) || c.Workflow != "" || c.Draft() {
			return a, err
		}
	}
	a, err := s.childAccess(ctx, c.AgentCaller, run.ChildIdentity{Run: c.AgentRun})
	if err == nil && a.Child.Plan != nil && c.ModeName != a.Child.Plan.Mode {
		return domain.AgentAccess{}, run.ErrAgentBinding
	}
	return a, err
}
