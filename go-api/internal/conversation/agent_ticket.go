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

type callTicket struct {
	Parent  string `json:"parent_run_id"`
	Native  string `json:"run_id"`
	Child   string `json:"child_call_id,omitempty"`
	ID      string `json:"file_id"`
	Message string `json:"message_id,omitempty"`
	Local   bool   `json:"local_file"`
	Name    string `json:"name"`
	Media   string `json:"mime_type"`
	Max     int64  `json:"max_size"`
}

func fileTicket(o run.CallFileOwner, id string) callTicket {
	return callTicket{Parent: o.Parent.ID, Native: o.Native, Child: o.Child, ID: id}
}

func (s *Service) ticketURI(purpose string, c callTicket) (string, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return "", domain.ErrFileAccess
	}
	value, err := s.Workflows.Knowledge.Files.Preview.SealTicket("agent-call-files:"+purpose, raw, time.Now())
	if err != nil {
		return "", domain.ErrFileAccess
	}
	if purpose == "reply" {
		value = "reply." + value
		purpose = "download"
	}
	return "/files/agent-call/" + purpose + "?ticket=" + value, nil
}

func (s *Service) openTicket(ctx context.Context, purpose, ticket string) (callTicket, run.CallFileOwner, error) {
	var c callTicket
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
	c := fileTicket(o, uuid.NewString())
	c.Name, c.Media, c.Max = r.Filename, r.MIME, *r.MaxSize
	return s.ticketURI("upload", c)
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
	c := fileTicket(o, id)
	c.Local = method == "local_file"
	uri, err := s.ticketURI("download", c)
	if err != nil {
		return nil, err
	}
	if r.Frontend {
		uri = strings.TrimRight(files.BaseURL, "/") + uri
	}
	return object{"download_uri": uri, "filename": f.Name, "mime_type": f.Media, "size": f.Size, "allow_model_media": model}, nil
}
