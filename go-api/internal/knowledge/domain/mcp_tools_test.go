package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

// spec: knowledge-agent-access/list-tools
// spec: knowledge-agent-access/search-arguments
// spec: knowledge-agent-access/grep-browse-and-read-path-arguments
// spec: knowledge-agent-access/document-tool-arguments
// spec: knowledge-agent-access/tidy-findings-arguments
func TestKnowledgeMCPContracts(t *testing.T) {
	if len(KnowledgeMCP.Tools) != 11 || KnowledgeMCP.ServerInfo["name"] != "dify-knowledge" || KnowledgeMCP.Instructions == "" {
		t.Fatal("knowledge contract")
	}
	for _, raw := range KnowledgeMCP.Tools {
		var tool struct {
			Name        string
			Annotations struct{ ReadOnlyHint bool }
		}
		if err := json.Unmarshal(raw, &tool); err != nil || !tool.Annotations.ReadOnlyHint || !ValidKnowledgeTool(tool.Name) {
			t.Fatal(tool.Name, err)
		}
		schema := knowledgeSchemas[tool.Name]
		fields := Object{}
		for name, f := range schema.Properties {
			switch {
			case len(f.Enum) > 0:
				fields[name] = f.Enum[0]
			case f.Type == "integer":
				fields[name] = "1.00"
			case name == "path":
				fields[name] = "/knowledge/文档"
			case name == "cursor":
				fields[name] = strings.Repeat("a", 64)
			default:
				fields[name] = "a"
			}
		}
		v, issue := KnowledgeArguments(tool.Name, fields)
		if issue != "" || len(v) != len(fields) {
			t.Error(tool.Name, issue, v)
		}
		if _, issue = KnowledgeArguments(tool.Name, true); !strings.Contains(issue, "instance of _") {
			t.Fatal(tool.Name, issue)
		}
	}
	for _, test := range []struct {
		name, key string
		value     any
		want      string
	}{
		{"search", "query", "\u3000", "match pattern"},
		{"search", "mode", "invalid", "'deep'"},
		{"search", "maxResults", json.Number("50.1"), "fractional part"},
		{"grep", "limit", "51", "equal to 50"},
		{"browse", "path", "/knowledge/one\u2002two", "match pattern"},
		{"read_path", "path", "/knowledge", "match pattern"},
		{"read_document", "revision", false, "equal to 1"},
		{"list_documents", "cursor", strings.Repeat("文", 2049), "2048 characters"},
		{"list_tidy_findings", "cursor", "abc", "match pattern"},
		{"list_knowledge_bases", "other", true, "Extra inputs"},
	} {
		_, msg := KnowledgeArguments(test.name, Object{test.key: test.value})
		if !strings.Contains(msg, test.want) {
			t.Error(test.name, test.key, msg)
		}
	}
}
