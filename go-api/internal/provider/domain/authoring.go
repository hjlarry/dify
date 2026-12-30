package domain

// ToolDeclarations is a tenant-scoped snapshot of cached actions. Raw API
// bundles may include the request URL, so they are never prompt entries.
type ToolDeclarations struct {
	Kind, Provider, Label, Description string
	Actions                            string `json:"-"`
	Authed                             bool
}

// AuthoringTool describes a candidate action. A cached authentication flag
// is not a grant. Invocation still goes through the runtime resolver.
type AuthoringTool struct {
	Kind, Provider, ProviderLabel, ProviderDescription string
	Plugin, Identifier, Name, Label, Description       string
	Tags                                               []string
	Parameters                                         []Object
	Output                                             Object
	NeedsCredentials, CachedAuth                       bool
}
