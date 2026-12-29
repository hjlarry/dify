package transport

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// The two audio tools expose additional form controls from the active workspace
// models. Plugin credentials and inactive installations stay off the wire.
func (a API) audioParameters(ctx context.Context, sc domain.Scope, tools []object) error {
	ws, err := a.Service.Workspace(ctx, sc)
	if err != nil {
		return err
	}
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		typ := "speech2text"
		if name == "tts" {
			typ = "tts"
		}
		var available []object
		for _, p := range ws.Providers {
			if !p.Supports(typ) {
				continue
			}
			models, err := a.Service.Models(ctx, ws, p, typ)
			if err != nil {
				return err
			}
			for _, model := range models {
				model["provider"] = p.ID.String()
				available = append(available, model)
			}
		}
		base, _ := tool["parameters"].([]any)
		tool["parameters"] = append(base, audioSelections(name, available)...)
	}
	return nil
}

func audioLabel(en, zh string) object {
	if zh == "" {
		zh = en
	}
	return object{"en_US": en, "zh_Hans": zh, "ja_JP": en, "pt_BR": en}
}

func audioSelect(name string, label, description, placeholder object, required bool, options []object) object {
	return object{"name": name, "label": label, "human_description": description, "placeholder": placeholder, "options": options, "required": required,
		"type": "select", "form": "form", "multiple": false, "scope": nil, "auto_generate": nil, "template": nil, "default": nil, "min": nil,
		"max": nil, "precision": nil, "show_on": []any{}, "llm_description": nil, "input_schema": nil}
}

func audioSelections(tool string, models []object) []any {
	option := func(value, label string) object {
		return object{"value": value, "label": audioLabel(label, ""), "icon": nil, "show_on": []any{}}
	}
	kind := "ASR"
	var placeholder object
	if tool == "tts" {
		kind = "TTS"
		placeholder = audioLabel("Select a model", "选择模型")
	}
	choices := []object{}
	params := []any{nil}
	for _, m := range models {
		id, _ := m["provider"].(string)
		model, _ := m["model"].(string)
		label := model + "(" + id + ")"
		key := id + "#" + model
		choices = append(choices, option(key, label))
		if tool != "tts" {
			continue
		}
		props, _ := m["model_properties"].(object)
		voices := []object{}
		for _, voice := range toolObjects(props["voices"]) {
			value, _ := voice["mode"].(string)
			name, _ := voice["name"].(string)
			if name != "" && value != "" {
				voices = append(voices, option(value, name))
			}
		}
		params = append(params, audioSelect("voice#"+key, audioLabel("Voice of "+label, ""), audioLabel("Select a voice for "+model+" model", ""), audioLabel("Select a voice", ""), false, voices))
	}
	description := audioLabel("All available "+kind+" models. You can config model in the Model Provider of Settings.", "所有可用的 "+kind+" 模型。你可以在设置中的模型供应商里配置。")
	params[0] = audioSelect("model", audioLabel("Model", ""), description, placeholder, true, choices)
	return params
}
