package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (s *Service) Inspect(ctx context.Context, p domain.Principal, v domain.DraftValue) (engine.Fields, error) {
	files := s.debugFiles(p)
	value, err := engine.RestoreValue(ctx, engine.Kind(v.Kind), []byte(v.Body), files.URL)
	if err != nil {
		return nil, identity.Reject(400, "invalid_param", "The draft variable is unreadable.")
	}
	var download string
	if v.Truncated && !value.Sensitive() && v.OriginalKind != "secret" {
		if v.Upload == "" || files.Storage.Store == nil {
			return nil, identity.Reject(400, "invalid_param", "Missing full variable content.")
		}
		f, err := files.Storage.Store.Upload(ctx, p.Tenant, v.Upload)
		if err != nil || f.Tenant != p.Tenant || f.AgentRun != "" {
			return nil, identity.Reject(400, "invalid_param", "Missing full variable content.")
		}
		download, err = files.Storage.URL(v.Upload, "file", true)
		if err != nil {
			return nil, err
		}
	}
	return usecase.DraftDetail(v, value, download), nil
}

func (s *Service) debugFiles(p domain.Principal) *adapter.Files {
	o := domain.RunOwner{Tenant: p.Tenant, User: p.User, Role: p.Role, App: p.App}
	return s.files(domain.Job{Execution: domain.Execution{Owner: o, Origin: "debugger"}})
}

func valueUploads(value engine.Value) []string {
	var ids []string
	add := func(item any) {
		if file, ok := item.(engine.File); ok && file.TransferMethod != "tool_file" && file.Reference != "" {
			ids = append(ids, file.RelatedID())
		}
	}
	raw := value.Raw()
	if items, ok := raw.([]any); ok {
		for _, item := range items {
			add(item)
		}
	} else {
		add(raw)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func (s *Service) EditVariable(ctx context.Context, p domain.Principal, v domain.DraftValue, name *string, raw any) (domain.DraftValue, error) {
	if name == nil && raw == nil {
		return v, nil
	}
	if !v.Editable {
		return v, identity.Reject(400, "invalid_param", "Draft variable is not editable.")
	}
	next := v
	if name != nil {
		if *name == "" || utf8.RuneCountInString(*name) > 255 || strings.ContainsRune(*name, 0) {
			return v, app.Invalid("Invalid variable name.")
		}
		selector, _ := json.Marshal([]string{v.Node, *name})
		if utf8.RuneCount(selector) > 254 {
			return v, app.Invalid("Variable selector is too long.")
		}
		next.Name = *name
	}
	var ids []string
	if raw != nil {
		if v.Node == "sys" && v.Name == "files" {
			next.Kind = string(engine.ArrayFile)
		}
		value, err := nodes.ParseDraftEdit(ctx, engine.Kind(next.Kind), raw, s.debugFiles(p).Resolve)
		if err != nil {
			return v, app.Invalid("Invalid draft variable value.")
		}
		b, err := json.Marshal(value.Raw())
		if err != nil {
			return v, app.Invalid("Invalid draft variable value.")
		}
		next.Body = string(b)
		ids = valueUploads(value)
	}
	return s.Runs.EditValue(ctx, p, v, next, nil, raw != nil, ids)
}

func (s *Service) ResetVariable(ctx context.Context, p domain.Principal, v domain.DraftValue) (domain.DraftValue, error) {
	draft, err := s.Runs.Definition(ctx, domain.Target{Principal: p, Draft: true})
	if err != nil {
		return v, err
	}
	if v.Node == "sys" && v.Name != "files" && v.Name != "query" {
		return v, app.Invalid("Cannot reset system variable.")
	}
	if !v.Editable {
		return v, nil
	}
	next := v
	var raw json.RawMessage
	if v.Node == "conversation" {
		defaults, err := app.ParseVariables(draft.Conversation)
		if err != nil {
			return v, err
		}
		for _, item := range defaults {
			if item.Name == v.Name {
				raw, err = json.Marshal(item.Value)
				if err != nil {
					return v, err
				}
				next.Kind = item.Type
				break
			}
		}
	} else if v.Execution != "" {
		if v.Node != "sys" {
			var graph struct {
				Nodes []struct {
					ID   string
					Data struct{ Type string }
				}
			}
			if json.Unmarshal([]byte(draft.Graph), &graph) != nil {
				return v, ErrVariables
			}
			found := false
			for _, n := range graph.Nodes {
				if n.ID == v.Node {
					if n.Data.Type == "assigner" {
						return v, nil
					}
					found = true
					break
				}
			}
			if !found {
				return v, app.Invalid("Cannot reset a variable of a node that left the draft.")
			}
		}
		if v.Kind == "secret" {
			return v, identity.Reject(409, "secret_variable_reset_unsupported", "This Secret variable cannot be restored to its last run value. Rerun the node that produced it to generate a new value.")
		}
		body, file, err := s.Runs.OriginalValue(ctx, p, v)
		if err != nil {
			return v, err
		}
		raw = []byte(body)
		if file != "" {
			b, err := s.debugFileBytes(ctx, p, file)
			var output map[string]json.RawMessage
			if err != nil || json.Unmarshal(b, &output) != nil {
				return v, ErrVariables
			}
			key := v.Name
			if v.Node == "sys" {
				key = "sys." + key
			}
			raw = output[key]
		}
	}
	if len(raw) == 0 {
		return domain.DraftValue{}, s.Runs.DeleteValues(ctx, p, v.ID, "", v.Updated)
	}
	value, err := engine.RestoreValue(ctx, engine.Kind(next.Kind), raw, s.debugFiles(p).URL)
	if err != nil {
		return v, app.Invalid("Cannot restore variable from its recorded output.")
	}
	next.Body = string(raw)
	return s.Runs.EditValue(ctx, p, v, next, &draft, true, valueUploads(value))
}

func (s *Service) InspectRun(ctx context.Context, p domain.Principal, run, node, output string) (usecase.OutputReport, *usecase.OutputPreview, error) {
	snap, err := s.Runs.OutputSnapshot(ctx, p, run, node)
	if err != nil {
		if errors.Is(err, domain.ErrNoRun) {
			err = identity.Reject(404, "workflow_run_not_found", "Workflow run not found.")
		}
		return usecase.OutputReport{}, nil, err
	}
	return usecase.InspectOutputs(ctx, s.debugFiles(p).Resolve, snap, node, output)
}

func (s *Service) debugFileBytes(ctx context.Context, p domain.Principal, id string) ([]byte, error) {
	store := s.debugFiles(p).Storage
	if store.Store == nil || store.Objects == nil {
		return nil, ErrVariables
	}
	upload, err := store.Store.Upload(ctx, p.Tenant, id)
	if err != nil || upload.Tenant != p.Tenant || upload.AgentRun != "" {
		return nil, ErrVariables
	}
	return store.Bytes(ctx, upload)
}
