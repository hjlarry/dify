package domain

import (
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

var (
	ErrAgentApp    = errtext.New("App not found.")
	ErrAgentTenant = errtext.New("App does not belong to the caller tenant.")
)

// AgentCaller contains the execution identity shared by model and tool callbacks.
// Neither the execution lease nor a credential selector can be supplied by the client.
type AgentCaller struct {
	Kind         string `json:"agent_config_version_kind,omitempty"`
	Tenant       string `json:"tenant_id"`
	User         string `json:"user_id"`
	Role         string `json:"user_from"`
	App          string `json:"app_id"`
	Origin       string `json:"invoke_from"`
	Conversation string `json:"conversation_id"`
	Workflow     string `json:"workflow_id"`
	Run          string `json:"workflow_run_id"`
	Node         string `json:"node_id"`
	Execution    string `json:"node_execution_id"`
	Agent        string `json:"agent_id"`
	Snapshot     string `json:"agent_config_version_id"`
}

func (c AgentCaller) Owner(mode string) run.RunOwner {
	return run.RunOwner{Tenant: c.Tenant, App: c.App, User: c.User, Role: c.Role, Mode: mode, Conversation: c.Conversation, Workflow: c.Workflow, Run: c.Run}
}

func (c AgentCaller) Mode() string {
	if c.Workflow == "" {
		return "agent_app"
	}
	if c.Origin == "debugger" || c.Origin == "validation" {
		return "single_step"
	}
	return "workflow_run"
}

func (c AgentCaller) Draft() bool {
	return c.Kind == "draft" || c.Kind == "build_draft"
}

func (c AgentCaller) Valid() bool {
	if c.Draft() {
		if c.Workflow != "" || c.Role != "account" || c.Origin != "debugger" {
			return false
		}
	} else if c.Kind != "" && c.Kind != "snapshot" {
		return false
	}
	p := c.Owner("").Principal()
	if !p.Valid() || uuid.Validate(c.Agent) != nil || uuid.Validate(c.Snapshot) != nil || strings.ContainsRune(c.Node, 0) {
		return false
	}
	if c.Workflow == "" {
		return uuid.Validate(c.Conversation) == nil && c.Execution == "" && c.Node == "" && c.Run == "" && (Caller{Principal: p, Mode: "agent", Origin: c.Origin}).Valid()
	}
	if uuid.Validate(c.Workflow) != nil || c.Node == "" || uuid.Validate(c.Execution) != nil || c.Conversation != "" && uuid.Validate(c.Conversation) != nil {
		return false
	}
	if c.Run == "" {
		return c.Mode() == "single_step" && c.Role == "account"
	}
	if uuid.Validate(c.Run) != nil {
		return false
	}
	switch c.Origin {
	case "debugger", "validation", "trigger", "explore", "openapi":
		return c.Role == "account"
	case "service-api", "web-app":
		return c.Role == "end-user"
	case "published":
		return true
	}
	return false
}

type AgentAccess struct {
	Lease string           `json:"-"`
	Child *run.ChildAccess `json:"-"`
	run.Execution
	Caller      AgentCaller
	Participant string
	Soul        run.AgentSoul `json:"-"`
}
