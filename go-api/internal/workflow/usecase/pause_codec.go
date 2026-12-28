package usecase

import (
	"encoding/json"
	"math"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Native pauses retain the host invocation for later re-pauses. The
// executable graph always comes from the owner-scoped workflow run.
type pauseObject struct {
	Version    string          `json:"version"`
	Owner      domain.RunOwner `json:"owner"`
	ID         string          `json:"pause_id"`
	Key        string          `json:"state_object_key"`
	Invocation json.RawMessage `json:"generate_entity"`
	Checkpoint json.RawMessage `json:"checkpoint"`
}

const nativeVersion = "dify-go/1"

type ResumeData struct {
	Invocation json.RawMessage `json:"-"`
	Checkpoint []byte          `json:"-"`
}

func EncodePause(o domain.RunOwner, row domain.Pause, plan *engine.Plan, data ResumeData) ([]byte, error) {
	if !row.Valid(o) || !ownsCheckpoint(o, plan, data.Checkpoint) {
		return nil, domain.ErrPause
	}
	return json.Marshal(pauseObject{Version: nativeVersion, Owner: o, ID: row.ID, Key: row.Key, Invocation: data.Invocation, Checkpoint: data.Checkpoint})
}

func ownsCheckpoint(o domain.RunOwner, p *engine.Plan, b []byte) bool {
	pool, err := engine.CheckpointPool(p, o.Run, b)
	if err != nil {
		return false
	}
	sys := pool.ByPrefix("sys")
	for key, want := range map[string]string{"app_id": o.App, "workflow_id": o.Workflow, "workflow_run_id": o.Run, "conversation_id": o.Conversation} {
		if v, ok := sys[key]; ok && v != nil && v != "" && v != want {
			return false
		}
	}
	// End-user sys.user_id can be an external session id. The internal end
	// user UUID is bound by the generate entity and the workflow_runs row.
	if v, ok := sys["user_id"]; ok && o.Role == "account" && v != o.User {
		return false
	}
	return true
}

func DecodePause(o domain.RunOwner, row domain.Pause, p *engine.Plan, data []byte) (ResumeData, error) {
	return DecodePauseWithSources(o, row, p, data, nil)
}

func DecodePauseWithSources(o domain.RunOwner, row domain.Pause, p *engine.Plan, data []byte, resolve engine.ResolveGraphonSource) (ResumeData, error) {
	var obj pauseObject
	if !row.Valid(o) || len(data) > 128<<20 || json.Unmarshal(data, &obj) != nil {
		return ResumeData{}, domain.ErrPause
	}
	switch obj.Version {
	case nativeVersion:
		if obj.ID != row.ID || obj.Key != row.Key || obj.Owner != o {
			return ResumeData{}, domain.ErrPause
		}
	case "1":
		var py struct {
			Elapsed float64 `json:"elapsed_time"`
			Runtime string  `json:"serialized_graph_runtime_state"`
			Filter  *string `json:"serialized_response_stream_filter_state"`
		}
		if json.Unmarshal(data, &py) != nil || py.Elapsed < 0 || py.Elapsed >= float64(math.MaxInt64)/float64(time.Second) || !ownsPythonRun(o, p, obj.Invocation) {
			return ResumeData{}, domain.ErrPause
		}
		snapshot := engine.GraphonSnapshot{ResolveSource: resolve, Runtime: []byte(py.Runtime), Elapsed: time.Duration(py.Elapsed * float64(time.Second)), RunID: o.Run}
		if py.Filter != nil {
			if *py.Filter == "" {
				return ResumeData{}, domain.ErrPause
			}
			snapshot.Filter = []byte(*py.Filter)
		}
		state, err := engine.ImportGraphon(p, snapshot)
		if err != nil {
			return ResumeData{}, domain.ErrPause
		}
		obj.Checkpoint = state
	default:
		return ResumeData{}, domain.ErrPause
	}
	if !ownsCheckpoint(o, p, obj.Checkpoint) {
		return ResumeData{}, domain.ErrPause
	}
	return ResumeData{Invocation: obj.Invocation, Checkpoint: obj.Checkpoint}, nil
}

func ownsPythonRun(o domain.RunOwner, p *engine.Plan, b json.RawMessage) bool {
	var wrapper struct {
		Type   string
		Entity struct {
			User         string          `json:"user_id"`
			Role         string          `json:"user_from"`
			Source       string          `json:"invoke_from"`
			Execution    string          `json:"workflow_execution_id"`
			Run          string          `json:"workflow_run_id"`
			Conversation string          `json:"conversation_id"`
			Root         string          `json:"root_node_id"`
			Loop         json.RawMessage `json:"single_loop_run"`
			Iteration    json.RawMessage `json:"single_iteration_run"`
			Config       struct {
				Tenant   string `json:"tenant_id"`
				App      string `json:"app_id"`
				Mode     string `json:"app_mode"`
				Workflow string `json:"workflow_id"`
			} `json:"app_config"`
		}
	}
	if p == nil || json.Unmarshal(b, &wrapper) != nil || wrapper.Type != o.Mode {
		return false
	}
	v := wrapper.Entity
	cfg := v.Config
	run := v.Execution
	if o.Mode == "advanced-chat" {
		run = v.Run
	}
	if v.Role == "" {
		v.Role = "end-user"
		if v.Source == "debugger" || v.Source == "explore" || len(v.Loop) > 0 && string(v.Loop) != "null" || len(v.Iteration) > 0 && string(v.Iteration) != "null" {
			v.Role = "account"
		}
	}
	return v.Source != "" && v.Role == o.Role && v.User == o.User && cfg.Tenant == o.Tenant && cfg.App == o.App && cfg.Workflow == o.Workflow && cfg.Mode == o.Mode && run == o.Run &&
		(v.Conversation == "" || v.Conversation == o.Conversation) && (v.Root == "" || v.Root == p.RootID())
}
