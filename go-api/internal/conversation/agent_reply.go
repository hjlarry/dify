package conversation

import (
	"context"
	"path"
	"strings"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// The Service API never includes sandbox output cards. Issue fresh links
// from the consumed delivery for WebApp and account message views.
func (s *Service) replyFiles(ctx context.Context, c domain.Caller, conversation string, messages []string, stream bool) (map[string][]object, error) {
	if c.Mode != "agent" || c.Origin == "service-api" || stream && c.Origin != "debugger" && c.Origin != "web-app" {
		return nil, nil
	}
	wf := s.Workflows
	rows, err := wf.Runs.ReplyDeliveries(ctx, c.Principal, conversation, messages)
	if err != nil {
		return nil, err
	}
	result := map[string][]object{}
	owners := map[string]run.CallFileOwner{}
	seen := map[[2]string]bool{}
	for _, r := range rows {
		pair := [2]string{r.Message, r.ID}
		if seen[pair] {
			continue
		}
		owner, ok := owners[r.Launch]
		if !ok {
			owner, err = wf.ReopenCallFile(ctx, r.Launch, r.Native, "", false)
			if err != nil {
				owner = run.CallFileOwner{}
			}
			owners[r.Launch] = owner
		}
		if owner.Parent.Message != r.Message || wf.CheckCallObject(ctx, r.Key) != nil {
			continue
		}
		ticket := run.NewFileTicket(owner, r.ID)
		ticket.Message = r.Message
		uri, err := s.Workflows.CallTicketURI("reply", ticket)
		if err != nil {
			return nil, err
		}
		card := object{"filename": r.Name, "mime_type": r.Media, "size": r.Size, "type": run.MaterialKind(r.Media),
			"url": strings.TrimRight(wf.Knowledge.Files.BaseURL, "/") + uri, "transfer_method": "tool_file", "belongs_to": "assistant"}
		if stream {
			card["related_id"], card["extension"] = r.ID, path.Ext(r.Name)
			card["remote_url"], card["upload_file_id"] = "", ""
		} else {
			card["id"], card["upload_file_id"] = r.ID, nil
		}
		seen[pair] = true
		result[r.Message] = append(result[r.Message], card)
	}
	return result, nil
}

func (s *Service) downloadReply(ctx context.Context, ticket string) (string, []byte, error) {
	c, o, err := s.openTicket(ctx, "reply", ticket)
	if err != nil {
		return "", nil, err
	}
	p := o.Parent
	if c.Message == "" || c.Message != p.Message || o.Child != "" || c.Local {
		return "", nil, domain.ErrFileAccess
	}
	rows, err := s.Workflows.Runs.ReplyDeliveries(ctx, p.Principal, p.Conversation, []string{c.Message})
	if err != nil {
		return "", nil, err
	}
	for _, r := range rows {
		if r.Launch != c.Parent || r.Native != c.Native || r.ID != c.ID {
			continue
		}
		files := s.Workflows.Knowledge.Files
		f, err := files.Store.ToolFile(ctx, p.Tenant, r.ID)
		if err != nil || f.Key != r.Key || f.Size != int64(r.Size) || f.AgentRun == "" {
			return "", nil, domain.ErrFileAccess
		}
		data, err := files.ToolBytes(ctx, f)
		if err != nil {
			return "", nil, run.CallError("file_deleted")
		}
		return r.Name, data, nil
	}
	return "", nil, domain.ErrFileAccess
}
