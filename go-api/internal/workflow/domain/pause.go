package domain

import (
	"errors"
	"time"
)

var ErrPause = errors.New("workflow pause is unavailable")

// RunOwner comes from the authenticated caller and the persisted run.
// User is the account or end-user row ID, not the public session identifier.
type RunOwner struct {
	Tenant, App, Workflow, Run, User, Role, Mode, Conversation string
}

func (o RunOwner) Valid() bool {
	return o.Tenant != "" && o.App != "" && o.Workflow != "" && o.Run != "" && o.User != "" && (o.Role == "account" || o.Role == "end-user") &&
		(o.Mode == "workflow" && o.Conversation == "" || o.Mode == "advanced-chat" && o.Conversation != "")
}

type Pause struct {
	ID       string     `json:"id"`
	Workflow string     `json:"workflow_id"`
	Run      string     `json:"workflow_run_id"`
	Key      string     `json:"state_object_key"`
	Resumed  *time.Time `json:"resumed_at"`
}

func (p Pause) Valid(o RunOwner) bool {
	return o.Valid() && p.ID != "" && p.Workflow == o.Workflow && p.Run == o.Run && p.Resumed == nil && p.Key != ""
}
