package usecase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type knowledgeChoices struct {
	identity.AccountStore
	conn    identity.KnowledgeConnection
	blocked string
}

func (m *knowledgeChoices) MCPKnowledgeChoices(_ context.Context, tenant, account string, ids []string) ([]identity.MCPKnowledgeChoice, error) {
	if tenant != m.conn.Tenant || account != m.conn.Account {
		return nil, domain.ErrSpaceDenied
	}
	rows := []identity.MCPKnowledgeChoice{}
	for _, id := range ids {
		if slices.Contains(m.conn.Controls, id) {
			rows = append(rows, identity.MCPKnowledgeChoice{ID: id, Enabled: id != m.blocked})
		}
	}
	return rows, nil
}

func knowledgeCaller() (*Service, *knowledgeChoices) {
	choices := &knowledgeChoices{conn: identity.KnowledgeConnection{Tenant: uuid.NewString(), Account: uuid.NewString(), Enabled: true, Controls: []string{uuid.NewString()}, Grant: uuid.NewString()}}
	s := &Service{Auth: &accounts.Console{Accounts: choices}, Spaces: &SpaceGateway{}}
	return s, choices
}

func TestKnowledgeReadBoundaries(t *testing.T) {
	s, m := knowledgeCaller()
	id := m.conn.Controls[0]
	var issued []string
	var sent []string
	var revoke, remap bool
	s.Spaces.issue = func(_ context.Context, a domain.SpaceAccess) (domain.SpaceGrant, error) {
		if _, err := a.Policy(); err != nil || a.Connection != m.conn.Grant || a.User != m.conn.Account || a.Control != id || a.App != "" {
			t.Fatal(a, err)
		}
		issued = append(issued, a.Operation+":"+a.Resource)
		if revoke && len(issued) > 1 {
			return domain.SpaceGrant{}, domain.ErrSpaceDenied
		}
		space := "s"
		if remap && len(issued) > 1 {
			space = "other"
		}
		return domain.SpaceGrant{SpaceAccess: a, Space: space, Token: a.Operation, Trace: "t"}, nil
	}
	s.ReadKnowledge = func(_ context.Context, g domain.SpaceGrant, args domain.Object) (domain.Object, error) {
		sent = append(sent, g.Token)
		switch g.Operation {
		case "getLogicalDocument":
			return domain.Object(knowledgeJSON(t, `{"id":"d","title":"guide","status":"ready","knowledgeSpaceId":"s","active":{"documentId":"d","documentAssetId":"asset","knowledgeSpaceId":"s","revision":4,"mimeType":"text/plain","sizeBytes":1},"rowVersion":3,"userMetadata":{},"updatedAt":"2026-01-01T11:00:00Z","createdAt":"2026-01-01T11:00:00Z"}`)), nil
		case "getDocumentOutline":
			return domain.Object{"knowledgeSpaceId": "s", "documentAssetId": "asset", "nodes": []any{}}, nil
		case "listDocumentChunks":
			if args["revision"] != 4 && args["revision"] != 2 {
				t.Fatal(args)
			}
			return domain.Object{"items": []any{}}, nil
		case "getTidySummary":
			return domain.Object{}, nil
		}
		return nil, errors.New("private diagnostic")
	}
	args := domain.Object{"knowledgeBaseId": id, "documentId": "d"}
	call := func(tool string, a domain.Object) (domain.Object, string) {
		issued = nil
		sent = nil
		return s.CallKnowledge(t.Context(), m.conn, "https://console/", tool, a)
	}
	for _, bad := range []domain.Object{{}, {"knowledgeBaseId": "another", "documentId": "d"}, {"knowledgeBaseId": id, "documentId": "d", "resource": "asset"}} {
		if _, msg := call("read_document", bad); msg == "" || len(issued) != 0 {
			t.Fatal(msg, issued)
		}
	}
	m.blocked = id
	if _, msg := call("read_document", args); !strings.Contains(msg, "not available to this connection") || len(issued) > 0 {
		t.Fatal(msg)
	}
	m.blocked = ""
	for _, tool := range []string{"read_document", "get_document_outline", "list_tidy_findings"} {
		for mode := range 2 {
			revoke = mode == 0
			remap = mode == 1
			input := args
			if tool == "list_tidy_findings" {
				input = domain.Object{"knowledgeBaseId": id}
			}
			out, msg := call(tool, input)
			if msg != "Your account may not do this in that knowledge base." || out != nil || len(issued) != 2 || len(sent) != 1 {
				t.Fatal(tool, msg, issued, sent)
			}
		}
	}
	revoke, remap = false, false
	out, msg := call("read_document", args)
	if msg != "" || out["revision"] != 4 || !slices.Equal(issued, []string{"getLogicalDocument:d", "listDocumentChunks:d"}) {
		t.Fatal(msg, issued)
	}
	if _, msg := call("get_document_outline", args); msg != "" || !slices.Equal(issued, []string{"getLogicalDocument:d", "getDocumentOutline:asset"}) {
		t.Fatal(msg, issued)
	}
	args["revision"] = 2
	out, msg = call("read_document", args)
	if msg != "" || out["revision"] != 2 || !slices.Equal(issued, []string{"listDocumentChunks:d"}) {
		t.Fatal(msg, issued)
	}
	if _, msg := call("search", domain.Object{"knowledgeBaseId": id, "query": "test"}); msg == "" || strings.Contains(msg, "private") {
		t.Fatal(msg)
	}
}

func TestKnowledgeListAndErrors(t *testing.T) {
	s, m := knowledgeCaller()
	var sent int
	ids := []string{"33333333-3333-3333-3333-333333333333", "22222222-2222-2222-2222-222222222222", "11111111-1111-1111-1111-111111111111"}
	m.conn.Controls = ids
	m.blocked = ids[1]
	s.Spaces.issue = func(_ context.Context, a domain.SpaceAccess) (domain.SpaceGrant, error) {
		if _, err := a.Policy(); err != nil || !slices.Equal(a.Batch, []string{ids[2], ids[0]}) {
			t.Fatal(a, err)
		}
		return domain.SpaceGrant{SpaceAccess: a, Space: "a", Spaces: []string{"a", "b"}, Token: "token", Trace: "trace"}, nil
	}
	s.ReadKnowledge = func(_ context.Context, g domain.SpaceGrant, args domain.Object) (domain.Object, error) {
		sent++
		if sent > 1 {
			return nil, errors.New("private diagnostic")
		}
		return domain.Object{"items": []any{domain.Object{"knowledgeSpaceId": "b", "name": "newest"}}}, nil
	}
	for _, name := range []string{"newest", ""} {
		out, msg := s.CallKnowledge(t.Context(), m.conn, "https://local/", "list_knowledge_bases", domain.Object{})
		if msg != "" || out["note"] == nil {
			t.Fatal(out, msg)
		}
		items := out["knowledgeBases"].([]domain.Object)
		if len(items) != 2 || items[0]["id"] != ids[0] || items[0]["name"] != name || items[1]["id"] != ids[2] {
			t.Fatal(items)
		}
	}
	m.conn.Controls = ids[1:2]
	out, msg := s.CallKnowledge(t.Context(), m.conn, "", "list_knowledge_bases", domain.Object{})
	if sent != 2 || msg != "" || len(out["knowledgeBases"].([]domain.Object)) != 0 {
		t.Fatal(out, msg)
	}
	for _, status := range []int{400, 403, 404, 409, 413, 422, 429, 503, 504} {
		for _, mode := range []string{"", "fast", "deep", "research"} {
			msg := knowledgeMessage(domain.KnowledgeRejection(status, nil), mode)
			if strings.Contains(msg, "mode 'fast'") != (slices.Contains([]int{429, 503, 504}, status) && slices.Contains([]string{"deep", "research"}, mode)) {
				t.Fatal(mode, status, msg)
			}
		}
	}
	if !strings.Contains(knowledgeMessage(context.DeadlineExceeded, ""), "took too long") {
		t.Error("timeout")
	}
}

// spec: knowledge-agent-access/knowledge-service-outage
// spec: knowledge-agent-access/error-texts
func TestKnowledgeOperationFailures(t *testing.T) {
	s, m := knowledgeCaller()
	args := domain.Object{"knowledgeBaseId": m.conn.Controls[0]}
	call := func(tool string) (domain.Object, string) {
		return s.CallKnowledge(t.Context(), m.conn, "https://console", tool, args)
	}
	if _, msg := call("unsupported"); msg != "Unknown tool" {
		t.Fatal(msg)
	}
	if _, msg := call("browse"); !strings.Contains(msg, "not available") {
		t.Fatal(msg)
	}
	m.conn.Enabled = false
	if _, msg := call("list_documents"); !strings.Contains(msg, "not available") {
		t.Fatal(msg)
	}
	m.conn.Enabled = true
	s.Spaces.issue = func(_ context.Context, a domain.SpaceAccess) (domain.SpaceGrant, error) {
		if _, err := a.Policy(); err != nil {
			t.Fatal(a, err)
		}
		return domain.SpaceGrant{SpaceAccess: a, Space: "s", Trace: "trace", Token: "test"}, nil
	}
	responses := map[string]string{
		"listKnowledgeFs":      `{"items":[],"path":"/knowledge","truncated":false}`,
		"listLogicalDocuments": `{"data":[]}`,
		"getLogicalDocument":   `{"id":"d","title":"guide","status":"pending","knowledgeSpaceId":"s","active":null,"rowVersion":3,"userMetadata":{},"updatedAt":"2026-01-01T11:00:00Z","createdAt":"2026-01-01T11:00:00Z"}`,
		"getTidySummary":       `{"documents":{"pending":0,"scanning":0,"complete":1,"failed":0},"findings":[]}`,
		"listTidyFindings":     `{"items":[]}`,
		"getTidySettings":      `{"enabled":true,"conflicts":true}`,
	}
	fail := ""
	var sent []string
	s.ReadKnowledge = func(_ context.Context, g domain.SpaceGrant, _ domain.Object) (domain.Object, error) {
		sent = append(sent, g.Operation)
		if g.Operation == fail {
			return nil, errors.New("private")
		}
		if responses[g.Operation] == "" {
			return nil, nil
		}
		return domain.Object(knowledgeJSON(t, responses[g.Operation])), nil
	}
	for _, tc := range []struct {
		tool string
		ops  []string
	}{
		{"browse", []string{"listKnowledgeFs"}},
		{"list_documents", []string{"listLogicalDocuments"}},
		{"list_tidy_findings", []string{"getTidySummary", "listTidyFindings", "getTidySettings"}},
		{"get_document", []string{"getLogicalDocument"}},
	} {
		if tc.tool == "get_document" {
			args["documentId"] = "d"
		}
		for i, op := range tc.ops {
			sent, fail = nil, op
			if result, msg := call(tc.tool); result != nil || msg == "" || strings.Contains(msg, "private") || !slices.Equal(sent, tc.ops[:i+1]) {
				t.Fatal(tc.tool, result, msg, sent)
			}
		}
		sent, fail = nil, ""
		if result, msg := call(tc.tool); msg != "" || result == nil || !slices.Equal(sent, tc.ops) {
			t.Fatal(tc.tool, result, msg, sent)
		}
	}
	sent = nil
	if result, msg := call("read_document"); result != nil || msg != domain.UnreadableDocument("pending").Error() || len(sent) != 1 {
		t.Fatal(result, msg, sent)
	}
	args["revision"] = 2
	if result, msg := call("read_document"); result != nil || msg == "" || sent[len(sent)-1] != "listDocumentChunks" {
		t.Fatal(result, msg, sent)
	}
}

// spec: knowledge-agent-access/successful-and-failed-calls
// spec: knowledge-agent-access/call-refused-for-a-knowledge-base-outside-the-connection
// spec: knowledge-agent-access/knowledge-base-argument-that-is-not-text
func TestKnowledgeToolAudit(t *testing.T) {
	s, member := knowledgeCaller()
	conn := member.conn
	conn.Client = "Local agent"
	id := conn.Controls[0]
	s.Spaces.issue = func(_ context.Context, a domain.SpaceAccess) (domain.SpaceGrant, error) {
		return domain.SpaceGrant{SpaceAccess: a, Space: "s", Token: "private-token", Trace: "trace"}, nil
	}
	reads := 0
	s.ReadKnowledge = func(_ context.Context, _ domain.SpaceGrant, _ domain.Object) (domain.Object, error) {
		reads++
		if reads > 1 {
			return nil, errors.New("private diagnostic")
		}
		return domain.Object{"data": []any{}}, nil
	}
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(old)
	for _, tc := range []struct {
		tool          string
		args          domain.Object
		base, failure any
	}{
		{"list_documents", domain.Object{"knowledgeBaseId": id}, id, nil},
		{"list_documents", domain.Object{"knowledgeBaseId": id}, id, "read_failed"},
		{"search", domain.Object{"knowledgeBaseId": "kb-other", "query": "private input"}, "kb-other", "unavailable"},
		{"search", domain.Object{"knowledgeBaseId": "kb-other"}, "kb-other", "invalid_arguments"},
		{"search", domain.Object{"knowledgeBaseId": []any{"private value"}}, nil, "invalid_arguments"},
		{"search", domain.Object{"knowledge_base_id": "private value"}, nil, "invalid_arguments"},
	} {
		buf.Reset()
		_, msg := s.CallKnowledge(t.Context(), conn, "", tc.tool, tc.args)
		var event domain.Object
		if err := json.Unmarshal(buf.Bytes(), &event); err != nil || strings.Contains(buf.String(), "private") {
			t.Fatal("expected exactly one sanitized event", err)
		}
		duration, ok := event["duration_ms"].(float64)
		if !ok || duration < 0 || event["audit"] != true || event["msg"] != "knowledge_agent.mcp_tool_call" ||
			event["account_id"] != conn.Account || event["tenant_id"] != conn.Tenant || event["grant_id"] != conn.Grant ||
			event["client"] != conn.Client || event["tool"] != tc.tool || event["knowledge_base_id"] != tc.base ||
			event["error"] != tc.failure || event["ok"] != (tc.failure == nil) || (msg == "") != (tc.failure == nil) {
			t.Errorf("wrong tool audit for %s, base=%v, failure=%v: %v", tc.tool, tc.base, tc.failure, event)
		}
	}
	if reads != 2 {
		t.Fatal("unexpected upstream reads", reads)
	}
}
