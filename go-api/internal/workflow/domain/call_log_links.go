package domain

type CallLogLocation struct {
	Surface      string  `json:"surface"`
	Call         string  `json:"call_id"`
	Agent        *string `json:"agent_id"`
	Conversation *string `json:"conversation_id"`
	Message      *string `json:"message_id"`
	App          *string `json:"app_id"`
	Run          *string `json:"workflow_run_id"`
	Execution    *string `json:"node_execution_id"`
	Node         *string `json:"node_id"`
	Source       *string `json:"source_call_id"`
}

func (o CallLogOrigin) Location(call string) *CallLogLocation {
	loc := &CallLogLocation{Call: call}
	switch {
	case o.SourceCall != "":
		loc.Surface = "native_agent"
		loc.Agent = &o.Agent
		loc.Source = &o.SourceCall
	case o.Message != "":
		loc.Surface = "agent_app"
		loc.Agent = &o.Agent
		loc.Message = &o.Message
		loc.Conversation = &o.Conversation
	case o.Run != "":
		loc.Surface = "workflow"
		loc.App = &o.App
		loc.Run = &o.Run
		loc.Execution = &o.Execution
	case o.Node != "":
		loc.Surface = "workflow_last_run"
		loc.App = &o.App
		loc.Node = &o.Node
		loc.Execution = &o.Execution
	default:
		return nil
	}
	return loc
}

// CallLinkOwner and the trace owner stay internal until the target's
// independent permissions have been resolved.
type CallLinkOwner struct {
	Parent, Agent, App, Surface, Call               string
	Conversation, Message, Run, Attempt, SourceCall string
	SameParent                                      bool
}

type CallTraceLink struct {
	Agent string `json:"-"`
	App   string `json:"-"`
	URL   string `json:"url"`
	Span  string `json:"span_id"`
}
