package domain

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

var (
	ErrTriggerEntry = errtext.New("This workflow uses a trigger entry and cannot be invoked through Web App, Service API, OpenAPI, or MCP.")
	ErrNoRun        = errors.New("workflow run not found")
	ErrNotStoppable = errors.New("workflow run cannot be stopped")
	ErrNoWorkflow   = errors.New("workflow not found")
	ErrRunConflict  = errors.New("workflow execution already exists or changed")
	ErrActiveLimit  = errors.New("too many active workflow requests")
	ErrLease        = errors.New("workflow task lease lost")
	ErrStopped      = errors.New("workflow execution stopped")
	ErrUncertain    = errors.New("worker interrupted during an external operation with an unknown outcome")
)

// Principal is provided by the authenticated host. An API session identifier
// must first be resolved to the permanent end_users row for this app.
type Principal struct{ Tenant, App, User, Role string }

func (o RunOwner) Principal() Principal { return Principal{o.Tenant, o.App, o.User, o.Role} }
func (p Principal) Valid() bool {
	return uuid.Validate(p.Tenant) == nil && uuid.Validate(p.App) == nil && uuid.Validate(p.User) == nil && (p.Role == "account" || p.Role == "end-user")
}
func (p Principal) StoredRole() string { return strings.ReplaceAll(p.Role, "-", "_") }

// ToolOwner accepts a graph run or a separately admitted agent message.
// Standalone agents have no workflow, run record or workflow job lease.
func (o RunOwner) ToolOwner(message string) bool {
	return o.Valid() || (o.Mode == "agent" || o.Mode == "agent-chat") && o.Principal().Valid() && o.Workflow == "" && o.Run == "" && uuid.Validate(o.Conversation) == nil && uuid.Validate(message) == nil
}

// PluginTool identifies an authenticated callback with only a resolved
// workspace and end-user. It never grants app, agent session or job access.
func (o RunOwner) PluginTool() bool {
	return o == (RunOwner{Tenant: o.Tenant, User: o.User, Mode: "plugin", Role: "end-user"}) && uuid.Validate(o.Tenant) == nil && uuid.Validate(o.User) == nil
}

func (o RunOwner) CanInvokeTool(message string) bool {
	return o.ToolOwner(message) || message == "" && o.PluginTool()
}

type Version struct {
	ID, App, Tenant, Mode, Type, Version, Kind string
	Graph                                      string `json:"-"`
	Features, Environment, Conversation        string
}
type Target struct {
	Principal
	Workflow string
	Draft    bool
}

// Execution is the immutable invocation carried over dispatch and process
// changes. Graph bytes live in workflow_runs, model credentials stay at
// their providers, and nested tools are pinned before the first attempt.
type Execution struct {
	Connections                                    *connection.Execution `json:"connection_context,omitempty"`
	TraceParent                                    string                `json:",omitempty"`
	TriggerLog, TriggerReservation                 string                `json:",omitempty"`
	LegacyDigest                                   []byte                `json:",omitempty"`
	Owner                                          RunOwner
	Task, Origin, Trigger, Session, Entry, Message string
	Definition                                     Version
	Inputs                                         json.RawMessage
	Arguments                                      json.RawMessage                  `json:",omitempty"`
	DefaultUploads                                 []string                         `json:",omitempty"`
	InputOrder                                     []string                         `json:",omitempty"`
	Tools                                          map[string]provider.WorkflowTool `json:",omitempty"`
	Query                                          string                           `json:",omitempty"`
	Round                                          int                              `json:",omitempty"`
	Reservation                                    string                           `json:",omitempty"`
	DebugContainer                                 bool                             `json:",omitempty"`
	TraceSession                                   string                           `json:",omitempty"`
	Trace                                          string                           `json:",omitempty"`
}

func (o RunOwner) Guest() connection.Guest {
	return connection.Guest{Tenant: o.Tenant, App: o.App, User: o.User}
}

func (e Execution) Valid() bool {
	o, v := e.Owner, e.Definition
	if !o.Valid() || !o.Principal().Valid() || uuid.Validate(o.Run) != nil || uuid.Validate(o.Workflow) != nil || uuid.Validate(e.Task) != nil || o.Conversation != "" && uuid.Validate(o.Conversation) != nil || e.Message != "" && uuid.Validate(e.Message) != nil || !json.Valid(e.Inputs) {
		return false
	}
	if v.ID != o.Workflow || v.App != o.App || v.Tenant != o.Tenant || v.Mode != o.Mode || v.Version == "" || v.Graph == "" || v.Type != "workflow" && o.Mode == "workflow" || v.Type != "chat" && o.Mode == "advanced-chat" {
		return false
	}
	if e.Connections != nil && (e.Origin != "web-app" || o.Role != "end-user" || !e.Connections.ValidFor(o.Guest(), o.Workflow)) {
		return false
	}
	if e.DebugContainer && (e.Origin != "debugger" || e.Entry == "" || !json.Valid(e.Arguments)) {
		return false
	}
	if e.Origin != "trigger" && (e.TriggerLog != "" || e.TriggerReservation != "") {
		return false
	}
	switch e.Origin {
	case "debugger":
		return e.Trigger == "debugging" && o.Role == "account" && v.Version == "draft"
	case "trigger":
		if o.Mode != "workflow" || v.Version == "draft" || e.Entry == "" || uuid.Validate(e.TriggerLog) != nil && len(e.LegacyDigest) == 0 {
			return false
		}
		return (e.Trigger == "schedule" && o.Role == "account") || ((e.Trigger == "plugin" || e.Trigger == "webhook") && o.Role == "end-user")
	case "service-api", "web-app", "openapi", "explore":
		return e.Trigger == "app-run" && v.Version != "draft"
	}
	return false
}

type Job struct {
	Execution
	Prior                         Run
	Lease, PauseID                string
	Attempt                       int
	Stopping, Uncertain, Admitted bool
	Checkpoint                    []byte
}

func (j Job) PluginCallback() bool {
	return j.Owner.PluginTool() && j.Task == "" && j.Message == "" && j.Lease == "" && j.PauseID == "" && j.Origin == "service-api"
}

type Run struct {
	Owner                                                RunOwner
	Version, Type, Task, Status, Error, Trigger, Message string
	Inputs, Outputs                                      json.RawMessage
	Elapsed                                              float64
	Tokens, Steps, Exceptions                            int
	Created                                              time.Time
	Finished                                             *time.Time
	Stopping                                             bool
}

func (r Run) Terminal() bool {
	return r.Status == "succeeded" || r.Status == "failed" || r.Status == "partial-succeeded" || r.Status == "stopped"
}
