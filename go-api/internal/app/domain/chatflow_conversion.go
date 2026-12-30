package domain

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	chat "github.com/langgenius/dify/go-api/internal/conversation/domain"
)

// ChatflowDraft implements the retained chat branch of 1.21.1 WorkflowConverter.
// The graph references only the new start node and runtime system variables.
func (c ClassicModel) ChatflowDraft() (*Draft, error) {
	provider, name := c.Selection()
	raw := obj(c["model"])
	mode, validMode := raw["mode"].(string)
	if provider == "" || name == "" || (raw["mode"] != nil && !validMode) {
		return nil, Invalid("Invalid model configuration.")
	}
	params := maps.Clone(obj(raw["completion_params"]))
	if params == nil {
		if raw["completion_params"] != nil {
			return nil, Invalid("Invalid model completion parameters.")
		}
		params = map[string]any{}
	}
	if _, ok := params["stop"]; !ok {
		params["stop"] = []any{}
	}
	stops, ok := params["stop"].([]any)
	if !ok {
		return nil, Invalid("Invalid stop sequences.")
	}
	for _, stop := range stops {
		if _, ok := stop.(string); !ok {
			return nil, Invalid("Invalid stop sequence.")
		}
	}
	model := View{"provider": provider, "name": name, "mode": raw["mode"], "completion_params": params}

	variables, replace, err := c.chatflowInputs()
	if err != nil {
		return nil, err
	}
	knowledge, err := c.chatflowKnowledge(model)
	if err != nil {
		return nil, err
	}
	prompt, prefix, err := c.chatflowPrompt(mode, knowledge != nil, replace)
	if err != nil {
		return nil, err
	}
	context := View{"enabled": knowledge != nil, "variable_selector": nil}
	if knowledge != nil {
		context["variable_selector"] = []string{"knowledge_retrieval", "result"}
	}
	features, vision := c.chatflowFeatures()
	nodes, edges := []View{}, []View{}
	add := func(id string, data View) {
		if len(nodes) > 0 {
			prev := text(nodes[len(nodes)-1]["id"])
			edges = append(edges, View{"id": prev + "-" + id, "source": prev, "target": id})
		}
		nodes = append(nodes, View{"id": id, "data": data, "position": nil})
	}
	add("start", View{"title": "START", "type": "start", "variables": variables})
	if knowledge != nil {
		add("knowledge_retrieval", knowledge)
	}
	add("llm", View{"title": "LLM", "type": "llm", "model": model, "prompt_template": prompt,
		"memory": View{"role_prefix": prefix, "window": View{"enabled": false}}, "context": context, "vision": vision})
	add("answer", View{"title": "ANSWER", "type": "answer", "answer": "{{#llm.text#}}"})
	graph, err := json.Marshal(View{"nodes": nodes, "edges": edges})
	if err != nil {
		return nil, err
	}
	flags, err := json.Marshal(features)
	if err != nil {
		return nil, err
	}
	return &Draft{Graph: graph, Features: flags, Force: true}, nil
}

func (c ClassicModel) chatflowInputs() ([]View, *strings.Replacer, error) {
	inputs := []View{}
	var pairs []string
	for _, entry := range entries(c["user_input_form"]) {
		item := obj(entry)
		if len(item) == 0 {
			continue
		}
		if len(item) != 1 {
			return nil, nil, Invalid("Invalid user input form.")
		}
		for kind, value := range item {
			v := obj(value)
			variable := text(v["variable"])
			switch kind {
			case "text-input", "paragraph", "number", "select", "checkbox":
			default:
				continue
			}
			if variable == "" || v["label"] == nil {
				return nil, nil, Invalid("Invalid user input form.")
			}
			pairs = append(pairs, "{{"+variable+"}}", "{{#start."+variable+"#}}")
			options := entries(v["options"])
			if options == nil {
				options = []any{}
			}
			inputs = append(inputs, View{"type": kind, "label": v["label"], "description": text(v["description"]), "variable": variable,
				"required": coerceClassicScalar(v["required"], "boolean") == true, "default": nil, "hide": false, "max_length": coerceClassicScalar(v["max_length"], "integer"),
				"options": options, "allowed_file_types": []any{}, "allowed_file_extensions": []any{},
				"allowed_file_upload_methods": []any{}, "json_schema": nil,
			})
		}
	}
	return inputs, strings.NewReplacer(pairs...), nil
}

func (c ClassicModel) chatflowKnowledge(model View) (View, error) {
	config := obj(c["dataset_configs"])
	items := slices.Clone(entries(obj(config["datasets"])["datasets"]))
	if agent := obj(c["agent_mode"]); agent["enabled"] == true {
		items = append(items, entries(agent["tools"])...)
	}
	var ids []string
	for _, item := range items {
		dataset := obj(obj(item)["dataset"])
		if id := text(dataset["id"]); dataset["enabled"] == true && id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	node := View{
		"title": "KNOWLEDGE RETRIEVAL", "type": "knowledge-retrieval",
		"query_variable_selector": []string{"sys", "query"}, "dataset_ids": ids,
		"retrieval_mode":          config["retrieval_model"],
		"single_retrieval_config": nil, "multiple_retrieval_config": nil,
	}
	switch config["retrieval_model"] {
	case "single":
		node["single_retrieval_config"] = View{"model": model}
	case "multiple":
		top, ok := config["top_k"]
		if !ok {
			top = 4
		}
		multiple := View{"top_k": coerceClassicScalar(top, "integer"), "score_threshold": nil, "reranking_model": obj(config["reranking_model"])}
		if config["score_threshold_enabled"] == true {
			multiple["score_threshold"] = coerceClassicScalar(config["score_threshold"], "number")
		}
		node["multiple_retrieval_config"] = multiple
	default:
		return nil, Invalid("Invalid dataset retrieval model.")
	}
	return node, nil
}
func (c ClassicModel) chatflowPrompt(mode string, knowledge bool, replace *strings.Replacer) (any, View, error) {
	switch c["prompt_type"] {
	case "simple":
		template := text(c["pre_prompt"])
		if template == "" {
			return nil, nil, Invalid("Simple prompt template is required")
		}
		if knowledge {
			template = chat.ContextTemplate + template
		}
		value := replace.Replace(template + "\n")
		if mode == "chat" {
			return []View{{"role": "user", "text": value}}, nil, nil
		}
		return View{"text": value}, View{"user": "Human", "assistant": "Assistant"}, nil
	case "advanced":
		if mode == "chat" {
			messages := []View{}
			for _, msg := range entries(obj(c["chat_prompt_config"])["prompt"]) {
				role, ok := obj(msg)["role"].(string)
				value, isText := obj(msg)["text"].(string)
				if !ok || !isText {
					return nil, nil, Invalid("Invalid chat prompt message.")
				}
				messages = append(messages, View{"role": role, "text": replace.Replace(value)})
			}
			return messages, nil, nil
		}
		cfg := obj(c["completion_prompt_config"])
		value := replace.Replace(text(obj(cfg["prompt"])["text"]))
		var prefix View
		if roles := obj(cfg["conversation_histories_role"]); len(roles) > 0 {
			prefix = View{"user": roles["user_prefix"], "assistant": roles["assistant_prefix"]}
		}
		return View{"text": strings.ReplaceAll(value, "{{#query#}}", "{{#sys.query#}}")}, prefix, nil
	default:
		return nil, nil, Invalid("Invalid prompt type.")
	}
}

func (c ClassicModel) chatflowFeatures() (View, View) {
	features := View{}
	for _, key := range []string{"opening_statement", "suggested_questions", "suggested_questions_after_answer",
		"file_upload", "sensitive_word_avoidance", "retriever_resource"} {
		features[key] = c[key]
	}
	for _, key := range []string{"speech_to_text", "text_to_speech"} {
		features[key] = View{"enabled": false}
	}
	upload := obj(c["file_upload"])
	vision := View{"enabled": false, "variable_selector": nil, "configs": nil}
	if upload["enabled"] == true {
		detail := text(obj(upload["image"])["detail"])
		if detail == "" {
			detail = "high"
		}
		count, ok := upload["number_limits"]
		if !ok {
			count = 3
		}
		methods := entries(upload["allowed_file_upload_methods"])
		if methods == nil {
			methods = []any{}
		}
		// FileUploadConfigManager adds image_config to the source feature copy.
		upload = maps.Clone(upload)
		upload["image_config"] = View{"detail": detail, "number_limits": count, "transfer_methods": methods}
		features["file_upload"] = upload
		vision = View{"enabled": true, "variable_selector": []string{"sys", "files"}, "configs": View{"detail": detail}}
	}
	return features, vision
}

type ChatConversion struct {
	Name           *string `json:"name"`
	IconType       *string `json:"icon_type"`
	Icon           *string `json:"icon"`
	IconBackground *string `json:"icon_background"`
	HoldAccess     bool    `json:"-"`
}

type ConvertedChat struct {
	ID                      string
	APIEnabled, SiteEnabled bool
}

// WorkflowService supplies defaults for omitted and null fields. Empty strings
// reach WorkflowConverter and inherit the source instead.
func (c ChatConversion) Metadata(source Metadata) Metadata {
	choose := func(inherited, explicit *string, fallback string) *string {
		if explicit == nil {
			return &fallback
		}
		if *explicit == "" {
			return inherited
		}
		return explicit
	}
	name := source.Name + "(workflow)"
	return Metadata{
		Mode: "advanced-chat", HoldAccess: c.HoldAccess, Name: *choose(&name, c.Name, "Default Name"),
		IconType:       choose(source.IconType, c.IconType, "emoji"),
		Icon:           choose(source.Icon, c.Icon, "🤖"),
		IconBackground: choose(source.IconBackground, c.IconBackground, "#FFEAD5"),
	}
}
