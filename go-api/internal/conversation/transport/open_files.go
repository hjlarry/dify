package transport

import (
	"context"
	"errors"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	files "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	datasets "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) RegisterOpenAPI(handle func(string, identity.OpenPolicy, func(http.ResponseWriter, *http.Request, identity.OpenCaller))) {
	policy := identity.OpenPolicy{Personal: true, Grant: true, External: true, App: identity.RunApp, WriteGrant: true}
	handle("upload.console_app.file", policy, a.openUpload)
	handle("get.run.event", policy, a.openEvents)
	handle("describe.run.form", policy, a.openForm)
	handle("submit.run.form", policy, a.openForm)
	policy.Resource = true
	handle("run.console_app.workflow", policy, a.openWorkflow(false))
	handle("run.console_app.chat", policy, a.openChat("chat", false))
	handle("run.console_app.advanced_chat", policy, a.openChat("advanced-chat", false))
	handle("stop.run", policy, a.openStopRun)
	handle("stop.task", policy, a.openStopTask)
	policy.App = identity.JobApp
	handle("wait.job", policy, a.openJob)
	handle("stop.job", policy, a.openJob)
	account := identity.OpenPolicy{Personal: true, Grant: true, App: identity.AccountApp, WriteGrant: true}
	handle("test.console_app.workflow", account, a.openGraph("workflow", "test", a.openWorkflow(true)))
	handle("test.console_app.advanced_chat", account, a.openGraph("advanced-chat", "test", a.openChat("advanced-chat", true)))
	handle("describe.run", account, a.openGraph("", "runs", a.openRunDetail(false)))
	handle("get.run.node", account, a.openGraph("", "runs", a.openRunDetail(true)))
	handle("test.node.workflow", account, a.openGraph("workflow", "test", a.openNode))
	handle("test.node.advanced_chat", account, a.openGraph("advanced-chat", "test", a.openNode))
	account.WriteGrant = false
	handle("get.run", account, a.openGraph("", "runs", a.openRuns))
}

// The request owns one transfer slot and one expanded byte budget, even
// when several variables point to the same transfer. Multipart bodies
// already have a total HTTP limit and do not acquire transfer slots.
type openUploads struct {
	service   *datasets.Service
	caller    identity.OpenCaller
	remaining int64
	release   func()
}

func (u *openUploads) close() {
	if u.release != nil {
		u.release()
		u.release = nil
	}
}

func (u *openUploads) load(ctx context.Context, id string, folder bool) (any, error) {
	transfers := u.service.Transfers
	if transfers == nil {
		return nil, identity.Reject(503, "file_transfers_disabled", "File transfers are turned off on this server.")
	}
	if u.release == nil {
		release, err := transfers.Hold()
		if err != nil {
			return nil, err
		}
		u.release = release
		u.remaining = transfers.MaxBytes()
	}
	parts, err := transfers.Load(ctx, u.caller.TransferOwner(), id, folder, u.remaining)
	if err != nil {
		return nil, err
	}
	byName := fields{}
	for _, part := range parts {
		u.remaining -= int64(len(part.Data))
		input := files.FileInput{Name: part.Name, Media: part.Media, Data: part.Data}
		if !folder {
			return input, nil
		}
		byName[part.Path] = input
	}
	return byName, nil
}

func (u *openUploads) resolve(ctx context.Context, value any, folder bool) (any, error) {
	switch v := value.(type) {
	case string:
		return u.load(ctx, v, folder)
	case []any:
		for i := range v {
			item, err := u.resolve(ctx, v[i], false)
			if err != nil {
				return nil, err
			}
			v[i] = item
		}
	case fields:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			item, err := u.resolve(ctx, v[key], false)
			if err != nil {
				return nil, err
			}
			v[key] = item
		}
	}
	return value, nil
}

func (u *openUploads) read(w http.ResponseWriter, r *http.Request, b *httpserver.OpenBody, name string, required, folder bool) (any, bool) {
	raw, ok := b.Take(name, required)
	if !ok {
		if required {
			b.ValidFields(w)
		}
		return nil, !required
	}
	value, err := u.resolve(r.Context(), raw, folder)
	if err == nil {
		return value, true
	}
	var problem *identity.Rejection
	if !errors.As(err, &problem) {
		reject(w, err)
		return nil, false
	}
	switch problem.Code {
	case "file_transfers_disabled":
		httpserver.WriteJSON(w, 503, fields{"code": problem.Code, "status": 503, "message": problem.Message, "hint": "Ask an admin to turn on OPENAPI_MCP_ENABLED."})
	case "transfers_busy":
		w.Header().Set("Retry-After", "5")
		reject(w, problem)
	default:
		status := problem.Status
		if problem.Code == "upload_not_found" {
			status = 400
		}
		httpserver.WriteError(w, status, problem.Code, name+": "+problem.Message)
	}
	return nil, false
}

func isOpenFile(v any) bool {
	switch v.(type) {
	case *multipart.FileHeader, files.FileInput:
		return true
	}
	return false
}

const expectedFile = "Input should be an instance of FileStorage"

func (u *openUploads) save(ctx context.Context, v any) (files.Upload, error) {
	var input files.FileInput
	switch f := v.(type) {
	case *multipart.FileHeader:
		media, _, _ := mime.ParseMediaType(f.Header.Get("Content-Type"))
		if media == "" {
			return files.Upload{}, files.ErrType
		}
		file, err := f.Open()
		if err != nil {
			return files.Upload{}, err
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil {
			return files.Upload{}, err
		}
		input = files.FileInput{Name: f.Filename, Media: media, Data: data}
	case files.FileInput:
		input = f
	default:
		return files.Upload{}, files.ErrNoFile
	}
	app := u.caller.App
	if u.caller.Account != "" {
		return u.service.Files.Save(ctx, files.Scope{Tenant: app.TenantID, Account: u.caller.Account}, input, false)
	}
	return u.service.Files.SaveVisitor(ctx, app.TenantID, app.AppID, app.EndUserID, input, false)
}

func (u *openUploads) bodyLimit() int64 {
	l := u.service.Files.Limits
	return (int64(max(l.File, l.Audio, l.Video, l.Image)) << 20) + (1 << 20)
}

func (a API) openUpload(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
	u := openUploads{caller: c, service: a.Service.Workflows.Knowledge}
	defer u.close()
	b, ok := httpserver.ReadOpenBody(w, r, "FileUploadPayload", u.bodyLimit(), "file")
	if !ok {
		return
	}
	value, ok := u.read(w, r, b, "file", true, false)
	if !ok {
		return
	}
	if !isOpenFile(value) {
		b.Reject("file", "is_instance_of", expectedFile)
	}
	if !b.ValidFields(w) {
		return
	}
	saved, err := u.save(r.Context(), value)
	if err != nil {
		reject(w, err)
		return
	}
	saved.Source, err = u.service.Files.URL(saved.ID, "file", false)
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 201, saved.Response())
}
