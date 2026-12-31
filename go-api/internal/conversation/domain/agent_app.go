package domain

import (
	"encoding/json"
	"maps"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

var ErrAgentNotPublished = errtext.New("Agent has not been published. Please publish the Agent before using the API.")

type AgentVersion struct {
	Agent, Snapshot, Home, Config, DraftKind string `json:"-"`
}

func (v AgentVersion) Scope(t Turn) run.AgentScope {
	return run.AgentScope{Owner: t.Owner(), Message: t.Message, Task: t.Task, AppAgent: v.Agent, AppVersion: v.Snapshot, DraftKind: v.DraftKind}
}

// Agent apps can retain legacy presentation settings. Only the selected
// snapshot may define the agent model, upload policy and application inputs.
func AgentFeatures(s run.AgentSoul, legacy []byte) ([]byte, error) {
	var features engine.Fields
	if json.Unmarshal(legacy, &features) != nil || features == nil {
		return nil, ErrConfig
	}
	if err := ApplyAgentPresentation(s, features); err != nil {
		return nil, err
	}
	features["prompt_type"], features["pre_prompt"] = "simple", s.Prompt.System
	features["model"] = engine.Fields{"name": s.Model.Model, "provider": s.Model.Provider, "mode": "chat", "completion_params": s.Model.Settings}
	return json.Marshal(features)
}

// ApplyAgentPresentation merges the active snapshot into legacy settings.
// Callers serving public responses must select only supported feature fields.
func ApplyAgentPresentation(s run.AgentSoul, features map[string]any) error {
	for k, v := range s.AppFeatures {
		if v != nil {
			features[k] = v
		}
	}
	upload := engine.Fields{"enabled": true, "number_limits": 3, "image": engine.Fields{"enabled": true},
		"allowed_file_types": []string{"document", "image", "audio", "video"}, "allowed_file_upload_methods": []string{"local_file", "remote_url"},
		"allowed_file_extensions": []string{"JPG", "JPEG", "PNG", "GIF", "WEBP", "SVG"}}
	if v, ok := s.AppFeatures["file_upload"]; ok {
		cfg, ok := v.(engine.Fields)
		if !ok {
			return ErrConfig
		}
		maps.Copy(upload, cfg)
	}
	features["file_upload"] = upload
	form := []engine.Fields{}
	for _, v := range s.AppVariables {
		if v.Name == "" || v.Type == "" {
			return ErrConfig
		}
		kind := "text-input"
		switch strings.ToLower(strings.TrimSpace(v.Type)) {
		case "number", "integer", "float":
			kind = "number"
		case "bool", "boolean":
			kind = "checkbox"
		case "paragraph", "long_text", "multiline":
			kind = "paragraph"
		}
		field := engine.Fields{"variable": v.Name, "label": v.Name, "required": v.Required}
		if v.Default != nil {
			field["default"] = v.Default
		}
		form = append(form, engine.Fields{kind: field})
	}
	features["user_input_form"] = form
	return nil
}

// AgentSettlement is private terminal state. The message lease is the only
// authority to apply it after the caller has requested a stop.
type AgentSettlement struct {
	Session          run.AgentSession
	State            engine.Fields
	Pending          []Thought
	Requested, Saved bool
	// A stop request can race with a successful or failed backend outcome.
	Outcome, StoppedAnswer string
}
