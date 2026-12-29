package usecase

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type OutputReport struct {
	Cursor int64         `json:"-"`
	Run    string        `json:"workflow_run_id"`
	Status string        `json:"workflow_run_status"`
	Nodes  []NodeOutputs `json:"node_outputs"`
}

type NodeOutputs struct {
	ID       string         `json:"node_id"`
	Kind     string         `json:"node_kind"`
	Name     string         `json:"node_display_name"`
	Status   string         `json:"node_status"`
	Started  *string        `json:"node_started_at"`
	Finished *string        `json:"node_completed_at"`
	Outputs  []OutputDetail `json:"outputs"`
}

type OutputDetail struct {
	Name        string       `json:"name"`
	Type        *string      `json:"type"`
	Status      string       `json:"status"`
	Preview     any          `json:"value_preview"`
	TypeCheck   *OutputCheck `json:"type_check"`
	OutputCheck *OutputCheck `json:"output_check"`
	Retried     int          `json:"retried"`
}

type OutputCheck struct {
	Passed bool    `json:"passed"`
	Reason *string `json:"reason"`
}

type OutputPreview struct {
	Node   string  `json:"node_id"`
	Name   string  `json:"output_name"`
	Type   *string `json:"type"`
	Status string  `json:"status"`
	Value  any     `json:"value"`
}

func inspectorTime(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	layout := "2006-01-02T15:04:05"
	if t.Nanosecond() != 0 {
		layout += ".000000"
	}
	stamp := t.UTC().Format(layout)
	return &stamp
}

// Top-level JSON key order is the fallback declaration order for nodes
// without a resolvable Agent binding. Preserve numbers without rounding.
func outputValues(raw string) (engine.Fields, []string) {
	if raw == "" || !json.Valid([]byte(raw)) {
		return nil, nil
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	token, _ := d.Token()
	if token != json.Delim('{') {
		return nil, nil
	}
	values := engine.Fields{}
	var names []string
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, nil
		}
		name := key.(string)
		var v any
		if d.Decode(&v) != nil {
			return nil, nil
		}
		if _, ok := values[name]; !ok {
			names = append(names, name)
		}
		values[name] = v
	}
	return values, names
}

type outputField struct{ name, kind, item string }

func outputFields(data engine.Fields, job string, names []string) []outputField {
	if (data["type"] == "agent" || data["type"] == "agent-v2") && fmt.Sprint(data["version"]) == "2" && data["agent_node_kind"] == "dify_agent" && job != "" {
		if parsed, err := app.StoredNodeJob(job); err == nil {
			var fields []outputField
			for _, raw := range app.EffectiveAgentOutputs(parsed) {
				decl, _ := raw.(engine.Fields)
				item, _ := decl["array_item"].(engine.Fields)
				fields = append(fields, outputField{outputString(decl, "name"), outputString(decl, "type"), outputString(item, "type")})
			}
			return fields
		}
	}
	fields := make([]outputField, len(names))
	for i, name := range names {
		fields[i].name = name
	}
	return fields
}

func outputString(obj engine.Fields, key string) string {
	s, _ := obj[key].(string)
	return s
}

func outputChecks(meta engine.Fields, key string) map[string]*OutputCheck {
	block, _ := meta[key].(engine.Fields)
	rows, _ := block["results"].([]any)
	checks := make(map[string]*OutputCheck, len(rows))
	for _, row := range rows {
		result, _ := row.(engine.Fields)
		name, ok := result["name"].(string)
		if !ok {
			continue
		}
		check := &OutputCheck{}
		switch result["status"] {
		case "ready", "not_produced", "passed":
			check.Passed = true
		}
		if reason, ok := result["reason"].(string); ok {
			check.Reason = &reason
		}
		checks[name] = check
	}
	return checks
}

func fileOutput(value any) bool {
	ref, _ := value.(engine.Fields)
	method, ok := ref["transfer_method"].(string)
	if method == "remote_url" {
		return outputString(ref, "url") != ""
	}
	return ok && outputString(ref, "reference") != ""
}

func linkOutput(ctx context.Context, resolve nodes.InputFileResolver, ref engine.Fields) {
	ref["preview_url"] = nil
	if ref["transfer_method"] == "remote_url" {
		// Inspection must not cause an outbound download of the recorded URL.
		raw := outputString(ref, "url")
		if u, err := url.Parse(raw); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" {
			ref["preview_url"] = raw
		}
		return
	}
	mapping := engine.Fields{"transfer_method": ref["transfer_method"], "reference": ref["reference"]}
	if file, err := resolve(ctx, mapping, false); err == nil && file.Link() != "" {
		ref["preview_url"] = file.Link()
	}
}

func (f outputField) value(ctx context.Context, resolve nodes.InputFileResolver, v any, full bool) any {
	if f.kind == "file" && fileOutput(v) {
		linkOutput(ctx, resolve, v.(engine.Fields))
	} else if files, ok := v.([]any); ok && f.kind == "array" && f.item == "file" {
		for _, item := range files {
			if !fileOutput(item) {
				return v
			}
		}
		for _, item := range files {
			linkOutput(ctx, resolve, item.(engine.Fields))
		}
	} else if text, ok := v.(string); ok && !full && len(text) > 500 {
		count := 0
		for i := range text {
			if count == 500 {
				return text[:i] + "…"
			}
			count++
		}
	}
	return v
}

func inspectNode(ctx context.Context, resolve nodes.InputFileResolver, id string, data engine.Fields, job string, r domain.OutputRecord, output string) (NodeOutputs, *OutputPreview) {
	n := NodeOutputs{ID: id, Kind: cmp.Or(outputString(data, "type"), r.Kind, "unknown"), Name: cmp.Or(outputString(data, "title"), r.Title, id), Started: inspectorTime(r.Started), Finished: inspectorTime(r.Finished), Outputs: []OutputDetail{}}
	switch r.Status {
	case "":
		n.Status = "idle"
	case "succeeded":
		n.Status = "ready"
	case "running":
		n.Status = "running"
	default:
		n.Status = "failed"
	}
	values, names := outputValues(r.Outputs)
	meta, _ := outputValues(r.Metadata)
	types, checks := outputChecks(meta, "output_type_check"), outputChecks(meta, "output_check")
	attempts, _ := meta["attempt"].(json.Number)
	retried := 0
	if n, err := attempts.Int64(); err == nil && n > 0 {
		retried = int(n)
	}
	for _, field := range outputFields(data, job, names) {
		if output != "" && field.name != output {
			continue
		}
		detail := OutputDetail{Name: field.name, Retried: retried, Status: n.Status}
		if field.kind != "" {
			detail.Type = &field.kind
		}
		value, exists := values[field.name]
		if n.Status == "idle" {
			detail.Status = "pending"
		} else if n.Status == "ready" {
			detail.TypeCheck, detail.OutputCheck = types[field.name], checks[field.name]
			switch {
			case detail.TypeCheck != nil && !detail.TypeCheck.Passed:
				detail.Status = "type_check_failed"
			case detail.OutputCheck != nil && !detail.OutputCheck.Passed:
				detail.Status = "output_check_failed"
			case values != nil && !exists:
				detail.Status = "not_produced"
			}
		}
		if output != "" {
			return n, &OutputPreview{Node: id, Name: output, Type: detail.Type, Status: detail.Status, Value: field.value(ctx, resolve, value, true)}
		}
		if n.Status == "ready" {
			detail.Preview = field.value(ctx, resolve, value, false)
		}
		n.Outputs = append(n.Outputs, detail)
	}
	return n, nil
}

// InspectOutputs reads only graph members. A single-output request resolves
// just that value, including the unabridged payload of a failed execution.
func InspectOutputs(ctx context.Context, resolve nodes.InputFileResolver, s domain.OutputSnapshot, node, output string) (OutputReport, *OutputPreview, error) {
	report := OutputReport{Cursor: s.Cursor, Run: s.Run, Status: s.Status, Nodes: []NodeOutputs{}}
	var graph struct {
		Nodes []any `json:"nodes"`
	}
	if json.Unmarshal([]byte(s.Graph), &graph) != nil {
		graph.Nodes = nil
	}
	for _, raw := range graph.Nodes {
		entry, _ := raw.(engine.Fields)
		rawID, ok := entry["id"]
		if !ok {
			continue
		}
		id := fmt.Sprint(rawID)
		if node != "" && id != node {
			continue
		}
		data, _ := entry["data"].(engine.Fields)
		n, preview := inspectNode(ctx, resolve, id, data, s.Jobs[id], s.Records[id], output)
		if output != "" {
			if preview == nil {
				return report, nil, identity.Reject(404, "node_output_not_declared", fmt.Sprintf("Output '%s' is not declared on node '%s'.", output, id))
			}
			return report, preview, nil
		}
		report.Nodes = append(report.Nodes, n)
		if node != "" {
			return report, nil, nil
		}
	}
	if node != "" {
		return report, nil, identity.Reject(404, "node_not_in_workflow_run", fmt.Sprintf("Node '%s' does not appear in workflow run '%s'.", node, s.Run))
	}
	return report, nil, nil
}
