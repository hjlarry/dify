package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// CallKnowledge is the tool boundary. Keep prompts, document contents,
// credentials and arbitrary upstream errors out of the audit trail.
func (s *Service) CallKnowledge(ctx context.Context, conn identity.KnowledgeConnection, console, tool string, raw any) (domain.Object, string) {
	started := time.Now()
	var auditError, control any
	if !domain.ValidKnowledgeTool(tool) {
		return nil, "Unknown tool"
	}
	defer func() {
		slog.InfoContext(ctx, "knowledge_agent.mcp_tool_call", "audit", true, "account_id", conn.Account, "tenant_id", conn.Tenant, "grant_id", conn.Grant, "client", conn.Client, "tool", tool, "knowledge_base_id", control, "ok", auditError == nil, "error", auditError, "duration_ms", time.Since(started).Milliseconds())
	}()
	args, issue := domain.KnowledgeArguments(tool, raw)
	if issue != "" {
		// Only the documented text field identifies a rejected request. Never
		// use the unvalidated value for access checks or record other arguments.
		fields, _ := raw.(domain.Object)
		if claimed, ok := fields["knowledgeBaseId"].(string); ok {
			control = claimed
		}
		auditError = "invalid_arguments"
		return nil, "Invalid arguments: " + issue
	}
	control = args["knowledgeBaseId"]
	id, _ := control.(string)
	if !conn.Enabled || s.Auth == nil {
		auditError = "disabled"
		return nil, knowledgeMessage(domain.ErrSpaceDisabled, "")
	}
	allowed, err := s.Auth.AllowedKnowledge(ctx, conn, id)
	if err != nil {
		auditError = "authorization_failed"
		return nil, knowledgeMessage(err, "")
	}
	console = strings.TrimRight(console, "/")
	if tool == "list_knowledge_bases" && len(allowed) == 0 {
		out, _ := knowledgeBases(console, len(conn.Controls), nil, domain.SpaceGrant{}, nil)
		return out, ""
	}
	if tool != "list_knowledge_bases" && (len(allowed) != 1 || allowed[0] != id) {
		auditError = "unavailable"
		return nil, fmt.Sprintf("Knowledge base %s is not available to this connection. Call list_knowledge_bases to see the ones you can use.", id)
	}
	p := domain.SpacePrincipal{Caller: domain.Caller{Role: "account", Tenant: conn.Tenant, User: conn.Account}, Channel: "interactive"}
	a := domain.SpaceAccess{SpacePrincipal: p, Control: id, Connection: conn.Grant}
	var result domain.Object
	if tool == "list_knowledge_bases" {
		a.Batch = slices.Clone(allowed)
		slices.Sort(a.Batch)
		a.Control = a.Batch[0]
		a.Operation = "batchSpaceSummaries"
		result, err = s.listKnowledge(ctx, a, console, len(conn.Controls), allowed)
	} else {
		result, err = s.runKnowledge(ctx, a, console+"/datasets/new/"+id, tool, args)
	}
	if err != nil {
		auditError = "read_failed"
		mode, _ := args["mode"].(string)
		return nil, knowledgeMessage(err, mode)
	}
	return result, ""
}

func knowledgeMessage(err error, mode string) string {
	var public *domain.KnowledgeToolError
	switch {
	case errors.As(err, &public):
		if (mode == "deep" || mode == "research") && (public.Status == 429 || public.Status == 503 || public.Status == 504) {
			return fmt.Sprintf("%s Mode '%s' may not be ready for this knowledge base; search again with mode 'fast'.", public.Message, mode)
		}
		return public.Message
	case errors.Is(err, domain.ErrSpaceDenied):
		return "Your account may not do this in that knowledge base."
	case errors.Is(err, domain.ErrSpaceDisabled):
		return "This knowledge base is not available right now."
	case errors.Is(err, context.DeadlineExceeded):
		return "The knowledge service took too long to answer. Ask for less at once (a narrower path or a smaller limit) or retry shortly."
	default:
		return "The knowledge service is temporarily unavailable; retry shortly."
	}
}

func (s *Service) listKnowledge(ctx context.Context, a domain.SpaceAccess, console string, selected int, allowed []string) (domain.Object, error) {
	if s.ReadKnowledge == nil {
		return nil, domain.ErrSpaceDisabled
	}
	g, err := s.Spaces.grant(ctx, a)
	if err != nil {
		return nil, err
	}
	reply, err := s.ReadKnowledge(ctx, g, nil)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil {
		if out, err := knowledgeBases(console, selected, allowed, g, reply); err == nil {
			return out, nil
		}
	}
	// Names are optional enrichment for an already authorized listing. Do
	// not substitute remote space identifiers when a batch cannot be read.
	return knowledgeBases(console, selected, allowed, g, nil)
}

func (s *Service) runKnowledge(ctx context.Context, a domain.SpaceAccess, base, tool string, args domain.Object) (domain.Object, error) {
	if s.ReadKnowledge == nil {
		return nil, domain.ErrSpaceDisabled
	}
	var space string
	read := func(operation, resource string) (knowledgeRow, error) {
		a.Operation = operation
		a.Resource = resource
		g, err := s.Spaces.grant(ctx, a)
		if err != nil {
			return nil, err
		}
		// A second read may follow a different document operation. Reauthorize
		// it, and never combine results across a remapped space.
		if space != "" && space != g.Space {
			return nil, domain.ErrSpaceDenied
		}
		space = g.Space
		reply, err := s.ReadKnowledge(ctx, g, args)
		if err != nil {
			return nil, err
		}
		if reply == nil {
			return nil, domain.ErrRetrieval
		}
		return reply, nil
	}
	switch tool {
	case "search":
		reply, err := read("retrieveEvidence", "")
		if err != nil {
			return nil, err
		}
		limit, _ := args["maxResults"].(int)
		return knowledgeSearch(reply, base, limit)
	case "grep", "browse", "read_path", "read_chunk":
		op := map[string]string{"grep": "grepKnowledgeFs", "browse": "listKnowledgeFs", "read_path": "catKnowledgeFs", "read_chunk": "openNodeKnowledgeFs"}[tool]
		reply, err := read(op, "")
		if err != nil {
			return nil, err
		}
		return knowledgeFiles(tool, args, reply)
	case "list_documents":
		reply, err := read("listLogicalDocuments", "")
		if err != nil {
			return nil, err
		}
		return knowledgeDocuments(reply, space, base)
	case "get_document", "get_document_outline", "read_document":
		id, _ := args["documentId"].(string)
		revision, _ := args["revision"].(int)
		if revision == 0 {
			reply, err := read("getLogicalDocument", id)
			if err != nil {
				return nil, err
			}
			doc, err := knowledgeDocument(reply, space, base, id)
			if err != nil || tool == "get_document" {
				return doc, err
			}
			if reply["active"] == nil {
				return nil, domain.UnreadableDocument(reply.text("status"))
			}
			active := reply.child("active")
			if tool == "get_document_outline" {
				asset := active.text("document_asset_id")
				outline, err := read("getDocumentOutline", asset)
				if err != nil {
					return nil, err
				}
				return knowledgeOutline(outline, space, asset, id)
			}
			revision = active.integer("revision")
			args["revision"] = revision
		}
		chunks, err := read("listDocumentChunks", id)
		if err != nil {
			return nil, err
		}
		return knowledgePassages(chunks, space, base, id, revision)
	case "list_tidy_findings":
		summary, err := read("getTidySummary", "")
		if err != nil {
			return nil, err
		}
		page, err := read("listTidyFindings", "")
		if err != nil {
			return nil, err
		}
		settings, err := read("getTidySettings", "")
		if err != nil {
			return nil, err
		}
		return knowledgeTidy(base, summary, page, settings)
	}
	return nil, domain.ErrSpaceRequest
}
