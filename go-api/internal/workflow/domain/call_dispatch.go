package domain

import "time"

type CallWork struct {
	CallPermit
	Record     CallRecord
	Generation int32
	Lease      time.Time
	Inactive   bool
}

type CallDecision struct {
	Snapshot     string
	Denied       CallError
	Slots        int
	Lease, Retry time.Duration
}

func (w CallWork) Pin() string {
	if w.Record.Target.Kind == "dify" && w.Record.Previous == "" {
		return ""
	}
	return w.Record.Snapshot
}

func (w CallWork) SubmissionAllowed(now time.Time) bool {
	r := w.Record
	return !w.Inactive && w.Token != "" && r.Snapshot != "" && r.Execution == "" && r.Status == "dispatching" && r.Terminal.IsZero() && r.StopRequested.IsZero() && now.Before(r.Deadline) && (w.Lease.IsZero() || now.Before(w.Lease))
}

type CallObservation struct {
	CallPermit
	Observer, Cursor string
	StopSent         bool
}

func (w CallWork) ChildScope(app string) AgentScope {
	o := RunOwner{Tenant: w.Parent.Tenant, App: app, Role: w.Parent.Role, User: w.Parent.User, Mode: "agent", Conversation: w.Record.Context}
	return AgentScope{Owner: o, Message: w.ID, Task: w.ID, AppAgent: w.Record.Target.ID, AppVersion: w.Record.Snapshot}
}

func (w CallWork) TemporaryScope(snapshot string) AgentScope {
	scope := w.ChildScope(w.Parent.App)
	scope.AppAgent, scope.AppVersion, scope.Temporary = w.Parent.Agent, snapshot, true
	return scope
}
