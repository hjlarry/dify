package transport

import (
	"context"
	"fmt"
	"maps"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func openActor(c identity.OpenCaller) domain.Caller {
	app := c.App
	p := run.Principal{Tenant: app.TenantID, App: app.AppID, User: app.EndUserID, Role: "end-user"}
	session := app.SessionID
	if c.Account != "" {
		p.User, p.Role, session = c.Account, "account", c.Account
	}
	return domain.Caller{Principal: p, Session: session, Mode: app.Mode, Origin: "openapi"}
}

func checkFileList(b *httpserver.OpenBody, path []any, values []any) {
	for i, f := range values {
		if !isOpenFile(f) {
			b.RejectAt(append(slices.Clone(path), i), "is_instance_of", expectedFile)
		}
	}
}

func openFileVariables(b *httpserver.OpenBody, raw any) fields {
	if raw == nil {
		return nil
	}
	vars, ok := raw.(fields)
	if !ok {
		b.Reject("files", "dict_type", "Input should be a valid dictionary")
		return nil
	}
	for _, key := range slices.Sorted(maps.Keys(vars)) {
		v := vars[key]
		if isOpenFile(v) {
			continue
		}
		list, ok := v.([]any)
		listPath := []any{"files", key, "list[is-instance[FileStorage]]"}
		if !ok || slices.ContainsFunc(list, func(item any) bool { return !isOpenFile(item) }) {
			b.RejectAt([]any{"files", key, "is-instance[FileStorage]"}, "is_instance_of", expectedFile)
			if !ok {
				b.RejectAt(listPath, "list_type", "Input should be a valid list")
			} else {
				checkFileList(b, listPath, list)
			}
		}
	}
	return vars
}

func openAttachments(b *httpserver.OpenBody, raw any) []any {
	if raw == nil {
		return nil
	}
	if _, ok := raw.(*multipart.FileHeader); ok {
		b.RejectAt([]any{"attachments", 0}, "is_instance_of", expectedFile)
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		b.Reject("attachments", "list_type", "Input should be a valid list")
		return nil
	}
	checkFileList(b, []any{"attachments"}, list)
	return list
}

func (u *openUploads) mapping(ctx context.Context, v any) (fields, error) {
	saved, err := u.save(ctx, v)
	if err != nil {
		return nil, err
	}
	return workflow.LocalFileMapping(saved.ID, saved.Extension, saved.Media), nil
}

func (u *openUploads) materialize(ctx context.Context, req *domain.Request, vars fields, attachments []any) error {
	keys := slices.Sorted(maps.Keys(vars))
	for _, name := range keys {
		if _, exists := req.Inputs[name]; exists {
			return identity.Reject(422, "invalid_param", fmt.Sprintf("files[%s]: %s is also given in inputs", name, name))
		}
	}
	for _, name := range keys {
		if list, ok := vars[name].([]any); ok {
			files := make([]any, len(list))
			for i, v := range list {
				f, err := u.mapping(ctx, v)
				if err != nil {
					return err
				}
				files[i] = f
			}
			req.Inputs[name] = files
		} else {
			f, err := u.mapping(ctx, vars[name])
			if err != nil {
				return err
			}
			req.Inputs[name] = f
		}
	}
	for _, v := range attachments {
		f, err := u.mapping(ctx, v)
		if err != nil {
			return err
		}
		req.Files = append(req.Files, f)
	}
	return nil
}

func openChatFields(b *httpserver.OpenBody, req *domain.Request) {
	if v := b.String("conversation_id", false, 0); v != nil && strings.TrimSpace(*v) != "" {
		id, err := uuid.Parse(strings.TrimSpace(*v))
		if err != nil {
			b.Reject("conversation_id", "value_error", "Value error, conversation_id must be a valid UUID")
		} else {
			req.Conversation = id.String()
		}
	}
	req.AutoName = b.BoolDefault("auto_generate_name", true)
}

type parsedOpenRun struct {
	domain.Request
	variables   fields
	attachments []any
}

// Validate the complete model before exposing a mode mismatch or writing
// any files. All identity fields come from the admitted app and its login.
func (u *openUploads) runRequest(w http.ResponseWriter, r *http.Request, mode string, draft bool) (parsedOpenRun, bool) {
	req := parsedOpenRun{Request: domain.Request{Caller: openActor(u.caller), Inputs: fields{}}}
	model := "WorkflowRunPayload"
	switch mode {
	case "advanced-chat":
		model = "AdvancedChatRunPayload"
	case "chat":
		model = "ChatRunPayload"
	}
	if draft {
		req.Origin = "debugger"
		if mode == "workflow" {
			model = "DraftWorkflowRunPayload"
		} else {
			model = "ChatRunPayload"
		}
	}
	b, ok := httpserver.ReadOpenBody(w, r, model, u.bodyLimit(), "files", "attachments")
	if !ok {
		return req, false
	}
	rawFiles, ok := u.read(w, r, b, "files", false, true)
	if !ok {
		return req, false
	}
	rawAttach, ok := u.read(w, r, b, "attachments", false, false)
	if !ok {
		return req, false
	}
	if !draft && mode != "chat" {
		if id := b.String("workflow_id", false, 0); id != nil {
			req.Workflow = *id
		}
	}
	if mode != "workflow" {
		openChatFields(b, &req.Request)
	}
	req.Inputs = openInputMap(b)
	vars := openFileVariables(b, rawFiles)
	attachments := openAttachments(b, rawAttach)
	if tenant := b.String("workspace_id", false, 0); tenant != nil && *tenant != "" && uuid.Validate(*tenant) != nil {
		b.Reject("workspace_id", "value_error", "Value error, must be a valid UUID")
	}
	if mode != "workflow" {
		if v := b.String("query", true, 0); v != nil {
			req.Query = strings.TrimSpace(*v)
			if req.Query == "" {
				b.Reject("query", "value_error", "Value error, query must not be blank")
			}
		}
	}
	if !b.Valid(w) {
		return req, false
	}
	if req.Mode != mode && !(mode == "chat" && req.Mode == "agent-chat") {
		httpserver.OpenModeMismatch(w)
		return req, false
	}
	if req.Workflow != "" && uuid.Validate(req.Workflow) != nil {
		httpserver.WriteError(w, 400, "bad_request", fmt.Sprintf("Invalid workflow_id format: '%s'. ", req.Workflow))
		return req, false
	}
	req.variables, req.attachments = vars, attachments
	return req, true
}

func openInputMap(b *httpserver.OpenBody) fields {
	if raw, exists := b.Take("inputs", false); exists {
		if values, valid := raw.(fields); valid {
			return values
		}
		b.Reject("inputs", "dict_type", "Input should be a valid dictionary")
	}
	return fields{}
}
