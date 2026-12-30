package domain

import (
	"encoding/json"
	"strconv"
)

// WebDefinition contains only data from the currently published version.
// The three sources are separate so legacy model columns cannot shadow a graph.
type WebDefinition struct {
	Graph                     *PublishedGraph
	Features, Agent, Language string
	Model                     []byte
}

type PublishedGraph struct {
	Nodes []struct {
		ID, Type string
		Data     map[string]any
	}
}

func (d WebDefinition) FeatureFields() (View, error) {
	fields := View{}
	if d.Graph != nil {
		if d.Features != "" {
			if err := json.Unmarshal([]byte(d.Features), &fields); err != nil {
				return nil, err
			}
			if fields == nil {
				fields = View{}
			}
		}
		normalizeImageUpload(obj(fields["file_upload"]))
		form := []any{}
		for _, n := range d.Graph.Nodes {
			if n.Type == "custom-note" || n.Data["type"] != "start" {
				continue
			}
			variables, _ := n.Data["variables"].([]any)
			for _, v := range variables {
				kind := text(obj(v)["type"])
				if kind == "" {
					return nil, ErrInvalid
				}
				form = append(form, map[string]any{kind: v})
			}
			break
		}
		fields["user_input_form"] = form
		return fields, nil
	}
	if len(d.Model) == 0 {
		return fields, nil
	}
	var row map[string]*string
	if err := json.Unmarshal(d.Model, &row); err != nil {
		return nil, err
	}
	fields["retriever_resource"] = View{"enabled": true}
	fields["sensitive_word_avoidance"] = View{"enabled": false, "type": "", "config": View{}}
	for k, value := range row {
		if value == nil || k == "agent_mode" {
			continue
		}
		if k == "opening_statement" {
			fields[k] = *value
			continue
		}
		if *value == "" || *value == "null" {
			continue
		}
		var v any
		if err := json.Unmarshal([]byte(*value), &v); err != nil {
			return nil, err
		}
		fields[k] = v
	}
	return fields, nil
}

func normalizeImageUpload(upload map[string]any) {
	image := obj(upload["image"])
	if image["enabled"] != true {
		return
	}
	limit := image["number_limits"]
	if s, ok := limit.(string); ok {
		if n, err := strconv.Atoi(s); err == nil {
			limit = n
		}
	}
	if limit == nil {
		limit = 3
	}
	methods := image["transfer_methods"]
	if methods == nil {
		methods = []string{"remote_url", "local_file"}
	}
	upload["enabled"], upload["number_limits"], upload["allowed_file_upload_methods"] = true, limit, methods
	if upload["allowed_file_types"] == nil {
		upload["allowed_file_types"] = []string{"image"}
	}
	if upload["allowed_file_extensions"] == nil {
		upload["allowed_file_extensions"] = []string{}
	}
	delete(upload, "image")
}

// Only wire-contract fields may cross the site boundary. In particular
// neither additional Agent Soul options nor graph node data are public.
func PublicParameters(fields View) View {
	out := View{"opening_statement": nil, "suggested_questions": []string{}, "user_input_form": []any{},
		"sensitive_word_avoidance": View{"enabled": false, "type": "", "configs": []any{}},
		"file_upload":              View{"image": View{"enabled": false, "number_limits": 3, "detail": "high", "transfer_methods": []string{"remote_url", "local_file"}}}}
	for _, k := range []string{"suggested_questions_after_answer", "retriever_resource", "show_thoughts"} {
		out[k] = View{"enabled": false}
	}
	for k := range out {
		if fields[k] != nil {
			out[k] = fields[k]
		}
	}
	for _, k := range []string{"annotation_reply", "speech_to_text", "text_to_speech"} {
		out[k] = View{"enabled": false}
	}
	return out
}

type IconSource struct{ Kind, Provider, Name string }

func (d WebDefinition) ToolSources() ([]IconSource, error) {
	var tools []map[string]any
	if d.Graph != nil {
		for _, n := range d.Graph.Nodes {
			if n.Type != "custom-note" && n.Data["type"] == "tool" {
				tools = append(tools, n.Data)
			}
		}
	} else if len(d.Model) > 0 {
		var row struct {
			AgentMode string `json:"agent_mode"`
		}
		if err := json.Unmarshal(d.Model, &row); err != nil {
			return nil, err
		}
		if row.AgentMode != "" {
			var agent struct{ Tools []map[string]any }
			if err := json.Unmarshal([]byte(row.AgentMode), &agent); err != nil {
				return nil, err
			}
			for _, item := range agent.Tools {
				if len(item) >= 4 {
					tools = append(tools, item)
				}
			}
		}
	}
	var result []IconSource
	for _, v := range tools {
		result = append(result, IconSource{Kind: text(v["provider_type"]), Provider: text(v["provider_id"]), Name: text(v["tool_name"])})
	}
	return result, nil
}
