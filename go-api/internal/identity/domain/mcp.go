package domain

const (
	KnowledgeResource         = "/openapi/v1/mcp/knowledge"
	OriginalKnowledgeResource = "/mcp/knowledge"
	MCPSignInLimit            = 50
)

type MCPResource struct {
	Path, Name string
	Scopes     []string
	Enabled    bool
}

func (r MCPResource) Matches(path string) bool {
	return path == r.Path || r.Path == KnowledgeResource && path == OriginalKnowledgeResource
}
