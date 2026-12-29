package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type AppPrompt struct {
	Query, Detail string
	Inputs        engine.Fields
	Files         []engine.File
}

func (p AppPrompt) text(s domain.AgentSoul) (string, error) {
	var lines []string
	for _, v := range s.AppVariables {
		value := p.Inputs[v.Name]
		if value == nil || value == "" {
			continue
		}
		var b bytes.Buffer
		encoder := json.NewEncoder(&b)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(value); err != nil {
			return "", err
		}
		lines = append(lines, "- "+v.Name+": "+pyjson.Format(b.Bytes(), false))
	}
	if len(lines) == 0 {
		return p.Query, nil
	}
	return "App inputs for this run:\n" + strings.Join(lines, "\n") + "\nThe above app inputs are run-specific. Do not treat them as Agent Soul or persistent memory.\n\n" + p.Query, nil
}

func (p AppPrompt) files(ctx context.Context, s domain.AgentSoul, models ModelRuntime, vision bool) ([]any, error) {
	parts := []any{}
	include := s.Temporary || len(s.Knowledge.Spaces) > 0
	for _, candidate := range s.Calls {
		if candidate["kind"] == "dify" {
			include = true
		}
	}
	var images []engine.File
	if vision {
		for _, f := range p.Files {
			if f.Type == "image" {
				images = append(images, f)
			}
		}
	}
	media, err := nativeImages(ctx, models, images, p.Detail)
	if err != nil {
		return nil, err
	}
	for _, f := range p.Files {
		if f.Type == "image" && vision {
			parts = append(parts, media[0])
			media = media[1:]
			if !include || f.TransferMethod != "local_file" {
				continue
			}
		}
		item := engine.Fields{"delivery": "download", "type": f.Type, "filename": optionalAgentString(f.Filename), "transfer_method": f.TransferMethod, "url": nil, "reference": nil}
		switch f.TransferMethod {
		case "remote_url":
			if f.RemoteURL == "" {
				return nil, domain.ErrAgentRequest
			}
			item["url"] = f.RemoteURL
		case "local_file", "tool_file", "datasource_file":
			id := f.RelatedID()
			if uuid.Validate(id) != nil {
				return nil, domain.ErrAgentRequest
			}
			item["reference"] = engine.FileReference(id)
		default:
			return nil, domain.ErrAgentRequest
		}
		parts = append(parts, item)
	}
	return parts, nil
}

func (r NativeRequest) BuildApp(ctx context.Context, models ModelRuntime, p AppPrompt) (domain.AgentRunRequest, error) {
	var empty domain.AgentRunRequest
	s := r.Session
	scope := s.Scope
	o := scope.Owner
	if o.Mode != "agent" || !o.ToolOwner(scope.Message) || o.Valid() || s.Agent == "" || s.Agent != scope.AppAgent || s.SnapshotID == "" || s.SnapshotID != scope.AppVersion || s.Participant == "" || s.BackendRef == "" || r.Output != nil || strings.TrimSpace(p.Query) == "" {
		return empty, domain.ErrAgentRequest
	}
	if (scope.DraftKind != "") != (r.InvokeFrom == "debugger") {
		return empty, domain.ErrAgentRequest
	}
	switch r.InvokeFrom {
	case "service-api", "web-app", "explore", "openapi", "debugger":
	default:
		return empty, domain.ErrAgentRequest
	}
	model, vision, err := NativeModel(ctx, models, o.Tenant, r.Soul.Model)
	if err != nil {
		return empty, err
	}
	text, err := p.text(r.Soul)
	if err != nil {
		return empty, err
	}
	files, err := p.files(ctx, r.Soul, models, vision)
	if err != nil {
		return empty, err
	}
	user := domain.AgentLayer{Name: "agent_app_user_prompt", Config: engine.Fields{"text": text, "files": files}}
	meta := engine.Fields{"tenant_id": o.Tenant, "app_id": o.App, "conversation_id": o.Conversation, "agent_id": s.Agent, "agent_config_snapshot_id": s.SnapshotID}
	req := domain.AgentRunRequest{Composition: domain.AgentComposition{Version: 2}, Key: scope.Message, Snapshot: s.Snapshot, Metadata: meta}
	identity := engine.Fields{"tenant_id": o.Tenant, "user_id": o.User, "user_from": o.Role, "app_id": o.App, "conversation_id": o.Conversation, "agent_id": s.Agent, "agent_config_version_id": s.SnapshotID, "agent_config_version_kind": scope.VersionKind(), "agent_mode": "agent_app", "invoke_from": r.InvokeFrom, "trace_id": optionalAgentString(r.Trace)}
	return r.compose(ctx, req, identity, model, vision, p.Files, user)
}
