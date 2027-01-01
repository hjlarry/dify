package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func externalNodeError(code, message string) error {
	return &engine.NodeError{Type: code, Message: message}
}

// Only a typed, stored File can become a fileRef. Object-shaped data must
// never be interpreted as a grant or rendered with an embedded file URL.
func externalTextValue(v any) bool {
	switch value := v.(type) {
	case engine.File:
		return false
	case map[string]any:
		if value["dify_model_identity"] == "__dify__file__" {
			return false
		}
		for _, child := range value {
			if !externalTextValue(child) {
				return false
			}
		}
	case []any:
		for _, child := range value {
			if !externalTextValue(child) {
				return false
			}
		}
	}
	return true
}

func externalTaskParts(job domain.ExternalJob, vars engine.Reader) ([]map[string]any, map[string]any, error) {
	outputs := map[string]string{}
	for _, field := range job.Fields {
		kind := field.Kind
		if field.Item != nil {
			kind += "[" + field.Item.Kind + "]"
		}
		outputs[field.Name] = field.Name + " (" + kind + ")"
	}
	parts := []map[string]any{}
	grants := map[string][]string{"granted_upload_file_ids": {}, "granted_tool_file_ids": {}}
	addText := func(text string) { parts = append(parts, map[string]any{"text": text}) }
	addFile := func(file engine.File) error {
		id := file.RelatedID()
		kind := map[string]string{"local_file": "upload", "remote_url": "upload", "tool_file": "tool", "datasource_file": "datasource"}[file.TransferMethod]
		if kind == "" || uuid.Validate(id) != nil {
			return externalNodeError("invalid_file_reference", "A task file must be stored and authorized.")
		}
		grant := "granted_upload_file_ids"
		if kind == "tool" {
			grant = "granted_tool_file_ids"
		}
		grants[grant] = append(grants[grant], id)
		parts = append(parts, map[string]any{"fileRef": map[string]any{"file_id": id, "kind": kind}})
		return nil
	}
	err := run.AgentTaskSegments(job.Task, func(text string) { addText(run.ExpandOutputMentions(text, outputs)) }, func(path []string) error {
		value, ok := vars.Get(path)
		if !ok {
			return externalNodeError("input_variable_missing", "An external task input variable is unavailable.")
		}
		raw := value.Raw()
		switch value.Kind() {
		case engine.FileKind:
			file, ok := raw.(engine.File)
			if !ok {
				return domain.ErrExternalInput
			}
			return addFile(file)
		case engine.ArrayFile:
			files, ok := raw.([]any)
			if !ok {
				return domain.ErrExternalInput
			}
			for _, item := range files {
				file, ok := item.(engine.File)
				if !ok {
					return domain.ErrExternalInput
				}
				if err := addFile(file); err != nil {
					return err
				}
			}
		default:
			if !externalTextValue(raw) {
				return externalNodeError("nested_file_input", "Use a typed file reference instead of a nested file.")
			}
			text, ok := raw.(string)
			if !ok {
				var err error
				text, err = pyjson.CompactSorted(raw)
				if err != nil {
					return domain.ErrExternalInput
				}
			}
			addText(text)
		}
		return nil
	})
	if len(parts) == 0 {
		addText("")
	}
	return parts, map[string]any{"granted_upload_file_ids": grants["granted_upload_file_ids"], "granted_tool_file_ids": grants["granted_tool_file_ids"]}, err
}

func externalNodeInputs(parts []map[string]any) engine.Fields {
	var task strings.Builder
	var refs []any
	for _, part := range parts {
		if text, ok := part["text"].(string); ok {
			task.WriteString(text)
		}
		if ref, ok := part["fileRef"].(map[string]any); ok {
			refs = append(refs, map[string]any{"file_id": ref["file_id"], "kind": ref["kind"]})
		}
	}
	result := engine.Fields{"agent_task": task.String()}
	if len(refs) > 0 {
		result["file_refs"] = refs
	}
	return result
}

func externalNodeValue(field domain.ExternalOutput, value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	switch field.Kind {
	case "file":
		raw, err := json.Marshal(value)
		var file engine.File
		if err != nil || json.Unmarshal(raw, &file) != nil || file.TransferMethod != "local_file" || uuid.Validate(file.RelatedID()) != nil {
			return nil, domain.ErrExternalOutput
		}
		file.Reference = engine.FileReference(file.RelatedID())
		return file, nil
	case "array":
		if field.Item == nil {
			return nil, domain.ErrExternalOutput
		}
		items, ok := value.([]any)
		if !ok {
			return nil, domain.ErrExternalOutput
		}
		out := make([]any, 0, len(items))
		for _, item := range items {
			v, err := externalNodeValue(*field.Item, item)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case "object":
		values, ok := value.(map[string]any)
		if !ok {
			return nil, domain.ErrExternalOutput
		}
		out := map[string]any{}
		for _, child := range field.Children {
			if raw, ok := values[child.Name]; ok {
				v, err := externalNodeValue(child, raw)
				if err != nil {
					return nil, err
				}
				out[child.Name] = v
			}
		}
		return out, nil
	}
	return value, nil
}

func (s *Service) RunExternalNode(ctx context.Context, owner run.RunOwner, from string, in engine.Invocation) (engine.Result, error) {
	var out engine.Result
	data := in.Node.Data()
	cfg := s.Auth.Config.ExternalAgents
	job, err := domain.ParseExternalJob(data)
	if err != nil || !domain.ExternalNode(data) {
		return out, externalNodeError("external_node_configuration_error", "Invalid External Agent node configuration.")
	}
	binding, err := (domain.PortableAgentNode{ID: in.Node.ID, Data: data}).ExternalBinding()
	if err != nil {
		return out, externalNodeError("agent_not_available", "Invalid External Agent binding.")
	}
	origin := "production"
	if from == "debugger" || from == "validation" {
		origin = "workflow_debug"
	}
	if owner.Run == "" {
		origin = "node_debug"
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	v := &domain.ExternalRun{
		ID: uuid.NewString(), Message: uuid.NewString(), Caller: in.ID, Agent: binding.Agent,
		Owner:    domain.ExternalOwner{Tenant: owner.Tenant, Actor: owner.User, Role: owner.Principal().StoredRole(), App: &owner.App, Origin: origin},
		Identity: domain.ExecutionIdentity{ID: in.ID, Node: in.Node.ID, Frame: in.FrameID, Conversation: owner.Conversation, WorkflowRun: owner.Run},
		Fields:   job.Fields, Policy: job.Policy, State: "waiting", Submission: "prepared", Cancel: "none", Remote: "unknown",
		Started: now, Logical: now.Add(time.Duration(cfg.Limits.Budget) * time.Second),
	}
	if in.SessionID == "" {
		v.Parts, v.Job, err = externalTaskParts(job, in.Variables)
		if err != nil {
			return out, err
		}
		if origin == "node_debug" {
			v.Job["_node_debug"] = map[string]any{"workflow_id": owner.Workflow, "error_strategy": data["error_strategy"], "defaults": in.Node.Defaults(), "nested": data["container_id"] != nil && data["container_id"] != ""}
		}
	}
	v, err = s.Apps.EnterExternalNode(ctx, domain.ExternalNodeRequest{Run: v, Workflow: owner.Workflow, WaitID: in.SessionID, Job: job, Enabled: cfg.Enabled})
	switch {
	case errors.Is(err, domain.ErrExternalDisabled):
		return out, externalNodeError("external_agents_disabled", "External Agents are disabled on this deployment.")
	case errors.Is(err, domain.ErrExternalConflict):
		return out, externalNodeError("workflow_revision_changed", "The saved external node job has changed.")
	case err != nil:
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, externalNodeError("agent_not_available", "The external agent or saved workflow binding is unavailable.")
	}
	if v.State == "waiting" || v.State == "retry_pending" {
		id := in.SessionID
		if id == "" {
			id = v.ID
		}
		return engine.Result{Await: engine.Pause{SessionID: id}}, nil
	}
	anchor := in.SessionID
	if anchor == "" {
		anchor = v.ID
	}
	out, err = s.externalNodeResult(ctx, v, anchor)
	if v.Error == "ambiguous_output" && data["error_strategy"] == "default-value" {
		var failure *engine.NodeError
		if errors.As(err, &failure) {
			failure.Uncertain = true
		}
	}
	return out, err
}

func (s *Service) externalNodeResult(ctx context.Context, v *domain.ExternalRun, anchor string) (engine.Result, error) {
	var out engine.Result
	var err error
	out.Inputs = externalNodeInputs(v.Parts)
	out.Metadata = engine.Fields{"agent_log": v.Result(anchor, nil)["metadata"]}
	if _, stats, e := s.Apps.ReadExternal(ctx, v.Scope(), v.ID, v.Owner.Origin); e == nil {
		if tokens, ok := stats["total_tokens"].(float64); ok && tokens >= 0 {
			out.Usage.Total = int64(tokens)
			out.Metadata["total_tokens"] = out.Usage.Total
		}
	}
	if v.State != "succeeded" {
		code, message := v.Error, v.Description
		if code == "" {
			code = "external_wait_ended"
		}
		if message == "" {
			message = "The external agent did not return a result."
		}
		return out, externalNodeError(code, message)
	}
	out.Outputs = engine.Fields{}
	for _, field := range v.Fields {
		value, ok := v.Outputs[field.Name]
		if !ok {
			continue
		}
		out.Outputs[field.Name], err = externalNodeValue(field, value)
		if err != nil {
			return out, externalNodeError("invalid_stored_output", "The stored agent output is invalid.")
		}
		out.Order = append(out.Order, field.Name)
	}
	return out, nil
}

// CompleteExternalDebug publishes a finished single-node test to Last Run and,
// if still current, to the debugger's typed variable store.
func (s *Service) CompleteExternalDebug(ctx context.Context) (bool, error) {
	v, anchor, err := s.Apps.ReadyExternalDebug(ctx)
	if err != nil || v == nil {
		return false, err
	}
	job, _ := v.Job["_node_debug"].(map[string]any)
	workflow, _ := job["workflow_id"].(string)
	if v.Owner.App == nil || v.Owner.Role != "account" || v.Owner.Origin != "node_debug" || v.WaitEnded == nil || workflow == "" || v.Caller != v.Identity.ID {
		return false, domain.ErrExternalConflict
	}
	p := run.Principal{Tenant: v.Owner.Tenant, App: *v.Owner.App, User: v.Owner.Actor, Role: "account"}
	n := run.NodeRecord{ID: v.Caller, Execution: v.Caller, App: p.App, Workflow: workflow, Node: v.Identity.Node, Type: "agent", Status: "succeeded", Finished: *v.WaitEnded}
	result, err := s.externalNodeResult(ctx, v, anchor)
	if err != nil {
		var failure *engine.NodeError
		if !errors.As(err, &failure) {
			return false, err
		}
		strategy, _ := job["error_strategy"].(string)
		n.Status, n.Error = "failed", failure.Message
		result.Outputs = engine.Fields{}
		if strategy == "fail-branch" || strategy == "default-value" && failure.Type != "ambiguous_output" {
			n.Status, n.Error = "exception", ""
			if strategy == "default-value" {
				defaults, _ := job["defaults"].(map[string]any)
				maps.Copy(result.Outputs, defaults)
			}
			result.Outputs["error_message"], result.Outputs["error_type"] = failure.Message, failure.Type
		}
	}
	if n.Inputs, err = json.Marshal(result.Inputs); err != nil {
		return false, err
	}
	if n.Outputs, err = json.Marshal(result.Outputs); err != nil {
		return false, err
	}
	if n.Metadata, err = json.Marshal(result.Metadata); err != nil {
		return false, err
	}
	values, err := execution.DraftOutputs(n, result, job["nested"] == true)
	if err != nil {
		return false, err
	}
	return true, s.ExternalDebug(ctx, p, anchor, n, values)
}
