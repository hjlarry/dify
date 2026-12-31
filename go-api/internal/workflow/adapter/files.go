package adapter

import (
	"context"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	datasets "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type FileWriter interface {
	CreateToolFile(context.Context, domain.Job, knowledge.Upload) error
}

// Files is shared by an invocation and its subworkflows. Its grants come
// exclusively from stored defaults and other host-authorized inputs.
type Files struct {
	Job         domain.Job
	Storage     datasets.Files
	Writer      FileWriter
	CallLookup  func(context.Context, string, string) (knowledge.Upload, error)
	grants      sync.Map
	published   sync.Map
	CallURI     func(string) (string, error)
	RestoreTool func(context.Context, string) (knowledge.Upload, func(string) (string, error), error)
}

func FileKind(extension, media string) string {
	ext := strings.TrimPrefix(strings.ToLower(extension), ".")
	if k := knowledge.FileKind(ext); k != "document" {
		return k
	}
	switch ext {
	case "txt", "markdown", "md", "mdx", "pdf", "html", "htm", "xlsx", "xls", "vtt", "properties", "doc", "docx", "csv", "eml", "msg", "ppt", "pptx", "xml", "epub", "odt":
		return "document"
	}
	media, _, _ = mime.ParseMediaType(media)
	return domain.MaterialKind(media)
}

func field(ref engine.Fields, keys ...string) string {
	for _, key := range keys {
		if s, ok := ref[key].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func (f *Files) lookup(ctx context.Context, method, id string, author bool) (knowledge.Upload, error) {
	o := f.Job.Owner
	if !o.Principal().Valid() && (!f.Job.PluginCallback() || author) || uuid.Validate(id) != nil || f.Storage.Store == nil {
		return knowledge.Upload{}, knowledge.ErrFile
	}
	if f.CallLookup != nil {
		return f.CallLookup(ctx, method, id)
	}
	var u knowledge.Upload
	var err error
	tool := method == "tool_file"
	if tool {
		u, err = f.Storage.Store.ToolFile(ctx, o.Tenant, id)
	} else {
		u, err = f.Storage.Store.Upload(ctx, o.Tenant, id)
	}
	if err != nil || u.ID != id || u.Tenant != o.Tenant {
		return knowledge.Upload{}, knowledge.ErrFile
	}
	if u.AgentRun != "" {
		if !tool {
			return knowledge.Upload{}, knowledge.ErrFile
		}
		if _, ok := f.publication(u); !ok {
			if f.RestoreTool == nil {
				return knowledge.Upload{}, knowledge.ErrFile
			}
			saved, uri, err := f.RestoreTool(ctx, u.ID)
			if err != nil || saved.ID != id || saved.AgentRun != u.AgentRun || saved.Key != u.Key || saved.Tenant != u.Tenant || uri == nil {
				return knowledge.Upload{}, knowledge.ErrFile
			}
			f.PublishTool(saved, uri)
		}
		return u, nil
	}
	if tool && f.Job.Message != "" && (o.Mode == "agent-chat" || o.Mode == "agent") && (u.Actor != o.User || u.Conversation != o.Conversation) {
		return knowledge.Upload{}, knowledge.ErrFile
	}
	if o.Role == "end-user" && (u.Actor != o.User || !tool && strings.ReplaceAll(u.Role, "_", "-") != "end-user") {
		_, granted := f.grants.Load(id)
		if tool || u.Role != "account" || !granted && !author && !slices.Contains(f.Job.DefaultUploads, id) {
			return knowledge.Upload{}, knowledge.ErrFile
		}
		if author {
			f.grants.Store(id, true)
		}
	}
	return u, nil
}

func fileExtension(name, media string) string {
	ext := strings.ToLower(path.Ext(name))
	if len(ext) > 1 {
		return ext
	}
	if options, _ := mime.ExtensionsByType(media); len(options) > 0 {
		return options[0]
	}
	return ".bin"
}

func (f *Files) Resolve(ctx context.Context, ref engine.Fields, author bool) (engine.File, error) {
	method := field(ref, "transfer_method")
	key := "upload_file_id"
	switch method {
	case "tool_file":
		key = "tool_file_id"
	case "datasource_file":
		key = "datasource_file_id"
	case "local_file", "remote_url":
	default:
		return engine.File{}, knowledge.ErrFile
	}
	item := engine.File{TransferMethod: method, Reference: field(ref, key, "reference", "related_id"), ID: field(ref, "id")}
	if method == "remote_url" && item.Reference == "" {
		uri := field(ref, "url", "remote_url")
		head, err := remoteFile(ctx, uri, http.MethodHead)
		if err != nil {
			return engine.File{}, err
		}
		_ = head.Body.Close()
		item.RemoteURL, item.URL, item.Size = uri, uri, head.ContentLength
		item.MIMEType, _, _ = mime.ParseMediaType(head.Header.Get("Content-Type"))
		_, params, _ := mime.ParseMediaType(head.Header.Get("Content-Disposition"))
		item.Filename = path.Base(strings.ReplaceAll(params["filename"], "\\", "/"))
		if item.Filename == "." {
			item.Filename = path.Base(head.Request.URL.Path)
		}
		item.Extension = fileExtension(item.Filename, item.MIMEType)
		item.Type = FileKind(item.Extension, item.MIMEType)
	} else {
		u, err := f.lookup(ctx, method, item.RelatedID(), author)
		if err != nil {
			return engine.File{}, err
		}
		item, err = f.stored(method, item.ID, u)
		if err != nil {
			return engine.File{}, err
		}
	}
	if specified := field(ref, "type"); specified != "" && specified != "custom" {
		if (f.Job.Origin == "service-api" || f.Job.Origin == "openapi") && specified != item.Type {
			return engine.File{}, knowledge.ErrType
		}
		item.Type = specified
	}
	if _, err := engine.NewValue(item); err != nil {
		return engine.File{}, knowledge.ErrFile
	}
	return item, nil
}

func (f *Files) stored(method, id string, u knowledge.Upload) (engine.File, error) {
	item := engine.File{TransferMethod: method, ID: id, Reference: engine.FileReference(u.ID), Filename: u.Name, MIMEType: u.Media, RemoteURL: u.Source, Size: u.Size}
	item.Extension = fileExtension(u.Name, u.Media)
	if u.Extension != "" {
		item.Extension = "." + strings.TrimPrefix(u.Extension, ".")
	}
	item.Type = FileKind(item.Extension, item.MIMEType)
	if method == "tool_file" {
		var uri string
		var err error
		if u.AgentRun == "" {
			uri, err = f.Storage.Preview.ToolURI(u.ID, item.Extension, time.Now())
		} else if f.CallURI != nil {
			uri, err = f.CallURI(u.ID)
		} else if grant, ok := f.publication(u); ok {
			uri, err = grant.uri(u.ID)
		} else {
			return engine.File{}, knowledge.ErrFile
		}
		if err != nil {
			return engine.File{}, err
		}
		item.URL = strings.TrimRight(f.Storage.BaseURL, "/") + uri
	} else {
		kind := "file"
		if item.Type == "image" {
			kind = "image"
		}
		uri, err := f.Storage.URL(u.ID, kind, false)
		if err != nil {
			return engine.File{}, err
		}
		item.URL = uri
		if method == "remote_url" {
			item.RemoteURL = uri
		}
	}
	return item, nil
}
func remoteFile(ctx context.Context, uri, method string) (*http.Response, error) {
	u, err := url.Parse(uri)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return nil, knowledge.ErrFile
	}
	req, err := http.NewRequestWithContext(ctx, method, uri, nil)
	if err != nil {
		return nil, knowledge.ErrFile
	}
	res, err := outbound.NewClient(30 * time.Second).Do(req)
	if err != nil {
		return nil, knowledge.ErrFile
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		_ = res.Body.Close()
		if method == http.MethodHead && (res.StatusCode == 405 || res.StatusCode == 501) {
			return remoteFile(ctx, uri, http.MethodGet)
		}
		return nil, knowledge.ErrFile
	}
	return res, nil
}
func (f *Files) Load(ctx context.Context, item engine.File, limit int64) ([]byte, error) {
	if limit < 0 || item.Size > limit {
		return nil, knowledge.ErrFile
	}
	if item.TransferMethod == "remote_url" && item.Reference == "" {
		res, err := remoteFile(ctx, item.RemoteURL, http.MethodGet)
		if err != nil {
			return nil, err
		}
		defer func() { _ = res.Body.Close() }()
		if res.ContentLength > limit {
			return nil, knowledge.ErrFile
		}
		b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil || int64(len(b)) > limit {
			return nil, knowledge.ErrFile
		}
		return b, nil
	}
	switch item.TransferMethod {
	case "local_file", "datasource_file", "tool_file", "remote_url":
	default:
		return nil, knowledge.ErrFile
	}
	u, err := f.lookup(ctx, item.TransferMethod, item.RelatedID(), false)
	if err != nil || u.Size > limit {
		return nil, knowledge.ErrFile
	}
	if item.TransferMethod == "tool_file" {
		return f.Storage.ToolBytes(ctx, u)
	}
	return f.Storage.Bytes(ctx, u)
}

func (f *Files) Store(ctx context.Context, name, media string, data []byte) (engine.File, error) {
	o := f.Job.Owner
	if !o.ToolOwner(f.Job.Message) && !f.Job.PluginCallback() || f.Writer == nil || f.Storage.Objects == nil {
		return engine.File{}, knowledge.ErrFile
	}
	if name == "" {
		name = "output" + fileExtension("", media)
	}
	if path.Ext(name) == "" {
		name += fileExtension("", media)
	}
	u, err := f.Storage.Limits.Prepare(knowledge.FileInput{Name: name, Media: media, Data: data}, false)
	if err != nil {
		return engine.File{}, err
	}
	u.ID, u.Actor, u.Tenant, u.Conversation = uuid.NewString(), o.User, o.Tenant, o.Conversation
	u.Key = "tools/" + o.Tenant + "/" + u.ID + "." + u.Extension
	item, err := f.stored("tool_file", "", u)
	if err != nil {
		return engine.File{}, err
	}
	if err = f.Storage.PersistTool(ctx, u, data, func(ctx context.Context, v knowledge.Upload) error {
		return f.Writer.CreateToolFile(ctx, f.Job, v)
	}); err != nil {
		return engine.File{}, err
	}
	return item, nil
}

func (f *Files) URL(ctx context.Context, item engine.File) (string, error) {
	if item.TransferMethod == "remote_url" && item.Reference == "" {
		return item.RemoteURL, nil
	}
	u, err := f.lookup(ctx, item.TransferMethod, item.RelatedID(), false)
	if err != nil {
		return "", err
	}
	current, err := f.stored(item.TransferMethod, item.ID, u)
	return current.URL, err
}

// QueryImage uses the same access grants as regular file reads, including
// defaults pinned to this execution. Remote URLs without storage are ineligible.
func (f *Files) QueryImage(ctx context.Context, c knowledge.Caller, item engine.File) (knowledge.QueryImage, error) {
	o := f.Job.Owner
	if c.Tenant != o.Tenant || c.User != o.User || c.Role != o.Role || item.Type != "image" || item.Reference == "" {
		return knowledge.QueryImage{}, knowledge.ErrFile
	}
	switch item.TransferMethod {
	case "local_file", "remote_url", "datasource_file", "tool_file":
	default:
		return knowledge.QueryImage{}, knowledge.ErrFile
	}
	u, err := f.lookup(ctx, item.TransferMethod, item.RelatedID(), false)
	if err != nil {
		return knowledge.QueryImage{}, err
	}
	return f.Storage.GrantQueryImage(c, u, item.TransferMethod == "tool_file", time.Now())
}

// Publications are local to this execution. Never infer them from the
// presence of a protected reference in an input or an arbitrary object.
type filePublication struct {
	native, key string
	uri         func(string) (string, error)
}

func (f *Files) publication(u knowledge.Upload) (filePublication, bool) {
	v, ok := f.published.Load(u.ID)
	g, _ := v.(filePublication)
	return g, ok && g.native == u.AgentRun && g.key == u.Key
}

func (f *Files) PublishTool(u knowledge.Upload, uri func(string) (string, error)) {
	if uri != nil && u.ID != "" && u.Tenant == f.Job.Owner.Tenant && u.AgentRun != "" {
		f.published.Store(u.ID, filePublication{native: u.AgentRun, key: u.Key, uri: uri})
	}
}
