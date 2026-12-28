package usecase

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func optional(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// Public values follow Graphon's runtime conversion. A trace envelope
// includes types and selectors, while the app returns the underlying values.
func publicValue(raw any) any {
	switch v := raw.(type) {
	case interface{ RuntimeValue() engine.Value }:
		return publicValue(v.RuntimeValue())
	case engine.Value:
		if v.Sensitive() {
			return v.Log()
		}
		return publicValue(v.Raw())
	case engine.File:
		data, err := v.MarshalJSON()
		var file engine.Fields
		if err != nil || json.Unmarshal(data, &file) != nil {
			return nil
		}
		file["related_id"], file["url"] = optional(v.RelatedID()), optional(v.Link())
		return file
	case []engine.File:
		out := make([]any, len(v))
		for i, f := range v {
			out[i] = publicValue(f)
		}
		return out
	case engine.Fields:
		return publicFields(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = publicValue(item)
		}
		return out
	case []engine.Fields:
		out := make([]engine.Fields, len(v))
		for i, item := range v {
			out[i] = publicFields(item)
		}
		return out
	}
	return raw
}
func publicFields(d engine.Fields) engine.Fields {
	if d == nil {
		return nil
	}
	out := engine.Fields{}
	for k, v := range d {
		out[k] = publicValue(v)
	}
	return out
}
func outputFiles(fields engine.Fields) []engine.Fields {
	files := []engine.Fields{}
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		add := func(value any) {
			if f, ok := value.(engine.Fields); ok && f["dify_model_identity"] == "__dify__file__" {
				files = append(files, f)
			}
		}
		switch v := fields[key].(type) {
		case []any:
			for _, item := range v {
				add(item)
			}
		case []engine.Fields:
			for _, item := range v {
				add(item)
			}
		default:
			add(v)
		}
	}
	return files
}

// Frame is serialized before the write, so a malformed node payload cannot
// leave a half-persisted stream event. The HTTP layer adds chat envelopes.
func Frame(j domain.Job, kind string, data engine.Fields) (domain.StreamEvent, error) {
	payload := engine.Fields{"event": kind, "task_id": j.Task, "data": data}
	switch kind {
	case "text_chunk", "reasoning_chunk":
	default:
		payload["workflow_run_id"] = j.Owner.Run
	}
	b, err := json.Marshal(payload)
	return domain.StreamEvent{Kind: kind, Body: b}, err
}
func emitFrame(c *domain.Change, j domain.Job, kind string, data engine.Fields) error {
	event, err := Frame(j, kind, data)
	if err != nil {
		return err
	}
	c.Events = append(c.Events, event)
	return nil
}

func FinishFrame(r domain.Run, creator json.RawMessage, files []engine.Fields) (domain.StreamEvent, error) {
	if !r.Terminal() || r.Finished == nil {
		return domain.StreamEvent{}, domain.ErrRunConflict
	}
	if files == nil {
		files = []engine.Fields{}
	}
	if len(creator) == 0 {
		creator = json.RawMessage("{}")
	}
	return Frame(domain.Job{Execution: domain.Execution{Owner: r.Owner, Task: r.Task}}, "workflow_finished", engine.Fields{
		"id": r.Owner.Run, "workflow_id": r.Owner.Workflow, "status": r.Status, "outputs": r.Outputs, "error": optional(r.Error), "elapsed_time": r.Elapsed, "total_tokens": r.Tokens, "total_steps": r.Steps,
		"created_at": r.Created.Unix(), "finished_at": r.Finished.Unix(), "created_by": creator, "exceptions_count": r.Exceptions, "files": files,
	})
}

func (h *History) Completion(out engine.Outcome, stopped bool) (domain.Completion, error) {
	j := h.Job
	now := time.Now().UTC()
	status := string(out.Status)
	if stopped || out.Status == engine.Aborted {
		status = "stopped"
		out.Error = cmp.Or(out.Error, "Workflow execution stopped.")
	}
	values := publicFields(out.Outputs)
	raw, err := json.Marshal(values)
	if err != nil {
		return domain.Completion{}, err
	}
	r := domain.Run{Owner: j.Owner, Task: j.Task, Version: j.Definition.Version, Status: status, Error: out.Error, Outputs: raw,
		Elapsed: out.Elapsed.Seconds(), Tokens: int(out.Usage.Total), Steps: out.Steps, Exceptions: out.Exceptions, Created: h.Position.Created, Finished: &now}
	if r.Status == "paused" {
		r.Finished = nil
		return domain.Completion{Run: r}, nil
	}
	event, err := FinishFrame(r, h.Position.Creator, outputFiles(values))
	return domain.Completion{Run: r, Events: []domain.StreamEvent{event}}, err
}

// RunInputs mirrors the workflow_started projection. The conversation ID
// belongs to the owning session and is deliberately excluded from replay.
func RunInputs(pool *engine.Pool, entry string) (json.RawMessage, error) {
	vars := pool.ByPrefix(entry)
	for name, v := range pool.ByPrefix("sys") {
		if name != "conversation_id" {
			vars["sys."+name] = v
		}
	}
	return json.Marshal(publicFields(vars))
}
