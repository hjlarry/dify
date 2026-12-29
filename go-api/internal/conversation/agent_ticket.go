package conversation

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Service) openTicket(ctx context.Context, purpose, ticket string) (run.CallFileTicket, run.CallFileOwner, error) {
	var c run.CallFileTicket
	var empty run.CallFileOwner
	raw, err := s.Workflows.Knowledge.Files.Preview.OpenTicket("agent-call-files:"+purpose, ticket, time.Now())
	if err != nil {
		return c, empty, err
	}
	if json.Unmarshal(raw, &c) != nil || !run.CallUUID(c.Parent) || !run.CallUUID(c.ID) || c.Max < 0 {
		return c, empty, domain.ErrFileAccess
	}
	o, err := s.Workflows.ReopenCallFile(ctx, c.Parent, c.Native, c.Child, purpose == "upload")
	if err != nil {
		return c, empty, domain.ErrFileAccess
	}
	return c, o, nil
}

func (s *Service) callUploadURI(ctx context.Context, r domain.AgentUpload) (string, error) {
	o, err := s.Workflows.OpenCallFile(ctx, *r.Authority, true)
	if err != nil || o.Parent.User != r.User || o.Parent.Role != r.ActorRole() || o.Parent.Tenant != r.Tenant ||
		(o.Child != "" || o.Parent.Surface == "agent_app") && o.Context != r.Conversation {
		return "", domain.ErrFileAccess
	}
	if utf8.RuneCountInString(r.Filename) > 255 || strings.ContainsAny(r.Filename, "/\\\x00\r\n") || r.Filename == "." || r.Filename == ".." {
		return "", run.CallError("invalid_filename")
	}
	c := run.NewFileTicket(o, uuid.NewString())
	c.Name, c.Media, c.Max = r.Filename, r.MIME, *r.MaxSize
	return s.Workflows.CallTicketURI("upload", c)
}

// Only unscoped root tools and remote links may use the ordinary file
// protocol. Data source files at the root resolve to explicit uploads.
func (s *Service) callDownloadURI(ctx context.Context, r domain.AgentDownload) (object, error) {
	o, err := s.Workflows.OpenCallFile(ctx, *r.Authority, false)
	if err != nil || o.Parent.User != r.User || o.Parent.Role != r.Role || o.Parent.Tenant != r.Tenant {
		return nil, domain.ErrFileAccess
	}
	method := r.File.Method
	if method == "remote_url" && o.Child == "" {
		return nil, nil
	}
	if method == "datasource_file" && o.Child == "" {
		method = "local_file"
	}
	if method != "local_file" && method != "tool_file" {
		return nil, domain.ErrFileAccess
	}
	id, err := run.MaterialID(r.File.Reference)
	if err != nil || r.File.URL != "" {
		return nil, run.ErrMaterialReference
	}
	files := s.Workflows.Knowledge.Files
	model := o.Child == ""
	if method == "tool_file" && o.Child == "" {
		f, err := files.Store.ToolFile(ctx, o.Parent.Tenant, id)
		if err != nil {
			return nil, domain.ErrFileAccess
		}
		if f.AgentRun == "" {
			return nil, nil
		}
		model = f.AgentRun == o.Native
	}
	f, err := s.Workflows.CallContent(ctx, o, method, id)
	if err != nil {
		return nil, err
	}
	if err = s.Workflows.CheckCallObject(ctx, f.Key); err != nil {
		return nil, err
	}
	c := run.NewFileTicket(o, id)
	c.Local = method == "local_file"
	uri, err := s.Workflows.CallTicketURI("download", c)
	if err != nil {
		return nil, err
	}
	if r.Frontend {
		uri = strings.TrimRight(files.BaseURL, "/") + uri
	}
	return object{"download_uri": uri, "filename": f.Name, "mime_type": f.Media, "size": f.Size, "allow_model_media": model}, nil
}
