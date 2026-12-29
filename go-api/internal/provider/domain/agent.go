package domain

type StrategyParameter struct {
	Name, Type string
	Required   bool
	Default    any
	Options    []struct{ Value any }
}

type AgentStrategy struct {
	Tenant, Identifier, Name, MetaVersion, Icon string
	ID                                          ID
	Parameters                                  []StrategyParameter
}

// AgentRequest is internal to the plugin transport. Only credential IDs
// for authorized callback tools are sent, never the raw provider keys.
type AgentRequest struct {
	Strategy                         AgentStrategy
	User, App, Conversation, Message string
	Parameters                       Object            `json:"-"`
	ToolCredentials                  map[string]string `json:"-"`
}

// AgentProvider is a tenant installation, separate from the selected
// strategy and its invocation parameters.
type AgentProvider struct {
	ToolProvider
	Meta Object
}
