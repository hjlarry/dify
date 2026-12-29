package domain

import (
	"encoding/json"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"
)

type SettingProblem struct{ Code, Parameter string }

func settingVisible(rules []AgentCondition, values Object) bool {
	for _, rule := range rules {
		if values[rule.Variable] != rule.Value {
			return false
		}
	}
	return true
}
func missingSetting(value any) bool {
	switch x := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return len(x) == 0
	case Object:
		return len(x) == 0
	}
	return false
}
func validDate(value any) bool {
	v, ok := value.(string)
	if !ok {
		return false
	}
	date, err := time.Parse(time.DateOnly, v)
	return err == nil && date.Year() != 0 && date.Format(time.DateOnly) == v
}
func validDateRange(value any) bool {
	var span Object
	switch v := value.(type) {
	case string:
		if json.Unmarshal([]byte(v), &span) != nil || span == nil {
			return validDate(strings.TrimSpace(v))
		}
	case Object:
		span = v
	default:
		return false
	}
	for _, key := range []string{"start", "end"} {
		if date := span[key]; date != nil && date != "" && !validDate(date) {
			return false
		}
	}
	start, _ := span["start"].(string)
	end, _ := span["end"].(string)
	return end == "" || start <= end
}

func (p AgentParameter) problem(value any, options []string, explicit bool) string {
	switch p.Type {
	case "model-selector", "app-selector":
		keys := []string{"app_id"}
		if p.Type == "model-selector" {
			keys = []string{"provider", "model", "model_type"}
		}
		selector, _ := value.(Object)
		for _, key := range keys {
			if x, _ := selector[key].(string); strings.TrimSpace(x) == "" {
				return "agent_tool_selector_invalid"
			}
		}
	case "select", "dynamic-select":
		if p.Type == "dynamic-select" && len(options) == 0 {
			return "agent_tool_options_pending"
		}
		values, isList := value.([]any)
		if !isList {
			values = []any{value}
		}
		for _, item := range values {
			name, ok := item.(string)
			if !ok || isList && !p.Multiple || !slices.Contains(options, name) {
				if !explicit {
					return "agent_tool_default_invalid"
				}
				return "agent_tool_option_invalid"
			}
		}
	}
	if p.Multiple {
		list, ok := value.([]any)
		if !ok {
			return "agent_tool_config_invalid"
		}
		for _, entry := range list {
			if _, ok := entry.(string); !ok {
				return "agent_tool_config_invalid"
			}
		}
		return ""
	}
	switch p.Type {
	case "number":
		if raw, ok := value.(string); ok {
			raw = strings.TrimSpace(raw)
			if strings.Contains(raw, ".") {
				if _, err := strconv.ParseFloat(raw, 64); err != nil {
					return "agent_tool_config_invalid"
				}
			} else if _, ok := new(big.Int).SetString(raw, 10); !ok {
				return "agent_tool_config_invalid"
			}
		}
	case "date":
		if !validDate(value) {
			return "agent_tool_config_invalid"
		}
	case "date-range":
		if !validDateRange(value) {
			return "agent_tool_config_invalid"
		}
	}
	return ""
}

// CheckSettings reports field names, never rejected values. Model-controlled
// arguments are excluded. Conditional fields see the same defaults as options.
func (a AgentAction) CheckSettings(input Object) []SettingProblem {
	effective := Object{}
	for _, p := range a.Parameters {
		v := input[p.Name]
		if v == nil {
			v = p.Default
		}
		effective[p.Name] = v
	}
	issues := []SettingProblem{}
	for _, p := range a.Parameters {
		if p.Form == "llm" || !settingVisible(p.ShowOn, effective) {
			continue
		}
		report := func(code string) { issues = append(issues, SettingProblem{Code: code, Parameter: p.Name}) }
		value, explicit := effective[p.Name], input[p.Name] != nil
		if p.Form != "form" || slices.Contains([]string{"file", "files", "system-files", "system_files", "secret-input"}, p.Type) {
			if p.Required || explicit && !missingSetting(value) {
				report("agent_tool_parameter_unsupported")
			}
			continue
		}
		options := []string{}
		for _, option := range p.Options {
			if strings.TrimSpace(option.Value) != "" && settingVisible(option.ShowOn, effective) {
				options = append(options, option.Value)
			}
		}
		if str, ok := value.(string); ok && p.Multiple {
			values := []any{}
			for _, part := range strings.Split(str, ",") {
				if v := strings.TrimSpace(part); v != "" {
					values = append(values, v)
				}
			}
			value = values
		}
		if p.Type == "select" {
			if len(options) == 0 {
				if p.Required || !missingSetting(value) {
					report("agent_tool_no_options")
				}
				continue
			}
			if value == nil && p.Required {
				value = options[0]
				if p.Multiple {
					value = []any{options[0]}
				}
			}
		}
		if missingSetting(value) {
			if p.Required && p.Type == "dynamic-select" && len(options) == 0 {
				report("agent_tool_options_pending")
			}
			if p.Required {
				report("agent_tool_runtime_parameter_missing")
			}
			continue
		}
		if problem := p.problem(value, options, explicit); problem != "" {
			report(problem)
		}
	}
	return issues
}
