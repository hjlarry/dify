package conversation

import (
	"context"
	"errors"
	"io"
	"mime"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func (s *Service) AgentUploadURI(ctx context.Context, r domain.AgentUpload) (string, error) {
	if r.MaxSize == nil || *r.MaxSize < 0 || r.Filename == "" || r.MIME == "" || r.Role != "" && r.Role != "account" && r.Role != "end-user" {
		return "", domain.ErrInvalid
	}
	if r.Authority != nil {
		return s.callUploadURI(ctx, r)
	}
	return s.signedUploadURI(ctx, r, true)
}

func (s *Service) signedUploadURI(ctx context.Context, r domain.AgentUpload, provision bool) (string, error) {
	o, err := s.Store.FileOwner(ctx, r.FileOwner, provision)
	if err != nil {
		return "", err
	}
	req := crypto.PluginUpload{Tenant: o.Tenant, User: o.User, Role: o.Role, Conversation: o.Conversation, Filename: r.Filename, MIME: r.MIME, MaxSize: r.MaxSize}
	uri, err := s.Workflows.Knowledge.Files.Preview.PluginUploadURI(req, time.Now())
	if err != nil {
		return "", domain.ErrInvalid
	}
	return uri, nil
}

func (s *Service) PluginUploadLimit() int64 {
	l := s.Workflows.Knowledge.Files.Limits
	return min(int64(max(l.File, l.Image, l.Audio, l.Video))<<20, 1<<31-1)
}

func pluginExtension(name, media string) string {
	if ext := strings.ToLower(path.Ext(name)); ext != "" {
		return ext
	}
	switch media {
	case "image/jpeg":
		return ".jpg"
	case "text/plain":
		return ".txt"
	case "audio/mpeg":
		return ".mp3"
	}
	if list, _ := mime.ExtensionsByType(media); len(list) > 0 {
		return list[0]
	}
	return ".bin"
}

func (s *Service) PluginUpload(ctx context.Context, g crypto.PluginUpload, stamp, nonce, sign string, stream io.Reader) (object, error) {
	files := s.Workflows.Knowledge.Files
	if !files.Preview.VerifyPluginUpload(g, stamp, nonce, sign, time.Now()) {
		return nil, domain.ErrFileGrant
	}
	o := domain.FileOwner{Tenant: g.Tenant, User: g.User, Role: g.Role, Conversation: g.Conversation}
	if _, err := s.Store.FileOwner(ctx, o, false); err != nil {
		return nil, domain.ErrFileGrant
	}
	limit := s.PluginUploadLimit()
	if g.MaxSize != nil {
		limit = min(limit, *g.MaxSize)
	}
	data, err := io.ReadAll(io.LimitReader(stream, limit+1))
	if err != nil {
		return nil, domain.ErrInvalid
	}
	if int64(len(data)) > limit {
		return nil, knowledge.ErrTooLarge
	}
	name := g.Filename
	if path.Ext(name) == "" {
		name += pluginExtension(name, g.MIME)
	}
	u, err := files.Limits.Prepare(knowledge.FileInput{Name: name, Media: g.MIME, Data: data}, false)
	if err != nil {
		return nil, err
	}
	u.ID, u.Tenant, u.Actor, u.Conversation = uuid.NewString(), o.Tenant, o.User, o.Conversation
	u.Key = "tools/" + o.Tenant + "/" + u.ID + "." + u.Extension
	uri, err := files.Preview.ToolURI(u.ID, u.Extension, time.Now())
	if err != nil {
		return nil, knowledge.ErrType
	}
	if err = files.PersistTool(ctx, u, data, func(ctx context.Context, f knowledge.Upload) error { return s.Store.SaveGrantedFile(ctx, o, f) }); err != nil {
		return nil, err
	}
	var conv any
	if o.Conversation != "" {
		conv = o.Conversation
	}
	return object{"id": u.ID, "reference": engine.FileReference(u.ID), "name": u.Name, "size": u.Size, "extension": "." + u.Extension, "mime_type": u.Media,
		"created_by": nil, "created_at": nil, "preview_url": strings.TrimRight(files.BaseURL, "/") + uri, "source_url": nil, "original_url": nil,
		"user_id": u.Actor, "tenant_id": u.Tenant, "conversation_id": conv, "file_key": u.Key}, nil
}

func (s *Service) AgentDownload(ctx context.Context, r domain.AgentDownload) (object, error) {
	if r.Role != "account" && r.Role != "end-user" {
		return nil, domain.ErrInvalid
	}
	switch r.Origin {
	case "service-api", "openapi", "web-app", "trigger", "explore", "debugger", "published", "validation":
	default:
		return nil, domain.ErrInvalid
	}
	if r.Authority != nil {
		data, err := s.callDownloadURI(ctx, r)
		if err != nil || data != nil {
			return data, err
		}
	}
	o, err := s.Store.FileOwner(ctx, domain.FileOwner{Tenant: r.Tenant, User: r.User, Role: r.Role}, false)
	if errors.Is(err, domain.ErrFileUser) {
		return nil, domain.ErrFileAccess
	}
	if err != nil {
		return nil, err
	}
	files := s.Workflows.Knowledge.Files
	m := r.File
	var u knowledge.Upload
	var uri string
	switch m.Method {
	case "remote_url":
		if m.URL == "" || m.Reference != "" {
			return nil, domain.ErrInvalid
		}
		f, err := s.Workflows.InputFiles(run.RunOwner{Tenant: o.Tenant, Role: o.Role, User: o.User})(ctx, object{"transfer_method": "remote_url", "url": m.URL}, false)
		if err != nil {
			return nil, domain.ErrFileAccess
		}
		u.Name, u.Media, u.Size, uri = f.Filename, f.MIMEType, f.Size, f.RemoteURL
	case "tool_file", "local_file", "datasource_file":
		id := (engine.File{Reference: m.Reference}).RelatedID()
		if uuid.Validate(id) != nil || m.Reference != engine.FileReference(id) || m.URL != "" {
			return nil, domain.ErrInvalid
		}
		if m.Method == "tool_file" {
			u, err = files.Store.ToolFile(ctx, o.Tenant, id)
		} else {
			u, err = files.Store.Upload(ctx, o.Tenant, id)
		}
		if err != nil || u.AgentRun != "" || u.Tenant != o.Tenant || o.Role == "end-user" && (u.Actor != o.User || m.Method != "tool_file" && strings.ReplaceAll(u.Role, "_", "-") != "end-user") {
			return nil, domain.ErrFileAccess
		}
		if m.Method == "tool_file" {
			uri, err = files.Preview.ToolURI(id, pluginExtension(u.Name, u.Media), time.Now())
		} else {
			uri, err = files.Preview.URI("file", id, false, time.Now())
		}
		if err != nil {
			return nil, domain.ErrFileAccess
		}
		if r.Frontend {
			uri = strings.TrimRight(files.BaseURL, "/") + uri
		}
	default:
		return nil, domain.ErrInvalid
	}
	if u.Name == "" {
		u.Name = "download.bin"
	}
	return object{"filename": u.Name, "mime_type": u.Media, "size": u.Size, "download_uri": uri}, nil
}

// ResolvePluginUser never interprets a plugin-supplied ID as an account.
func (s *Service) ResolvePluginUser(ctx context.Context, tenant, session string) (domain.FileOwner, error) {
	id, err := uuid.Parse(tenant)
	if err != nil {
		return domain.FileOwner{}, domain.ErrFileTenant
	}
	return s.Store.FileOwner(ctx, domain.FileOwner{Tenant: id.String(), User: session}, true)
}

// Plugins use the original signature without user_from and max_size.
// The streaming endpoint still checks the actor and configured file limits.
func (s *Service) PluginUploadURL(ctx context.Context, o domain.FileOwner, name, media string) (string, error) {
	o.Role = ""
	uri, err := s.signedUploadURI(ctx, domain.AgentUpload{FileOwner: o, Filename: name, MIME: media}, false)
	if err != nil {
		return "", err
	}
	return s.pluginFileURL(uri, false), nil
}

func (s *Service) pluginFileURL(uri string, external bool) string {
	if !strings.HasPrefix(uri, "/files/") {
		return uri
	}
	files := s.Workflows.Knowledge.Files
	base := files.BaseURL
	if !external && files.InternalURL != "" {
		base = files.InternalURL
	}
	return strings.TrimRight(base, "/") + uri
}

func (s *Service) PluginDownload(ctx context.Context, r domain.AgentDownload, external bool) (object, error) {
	r.Frontend = false
	r.Authority = nil
	data, err := s.AgentDownload(ctx, r)
	if err != nil {
		return nil, err
	}
	uri, _ := data["download_uri"].(string)
	data["download_url"] = s.pluginFileURL(uri, external)
	delete(data, "download_uri")
	return data, nil
}
