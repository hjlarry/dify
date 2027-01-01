package domain

import (
	"bytes"
	"encoding/json"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

const (
	ExternalTraceMetadata = "github.com/a2aproject/a2a-samples/extensions/traceability/v1/traceability"
	ExternalTraceMaxSteps = 4096
	ExternalTraceMaxBytes = 16 << 20
)

type ExternalCarrier struct {
	Source  string
	Payload any
}

type ExternalStep struct {
	Key       string     `json:"key"`
	Path      []string   `json:"trace_path"`
	Trace     string     `json:"trace_id"`
	ID        string     `json:"step_id"`
	Parent    *string    `json:"parent_step_id"`
	ParentKey *string    `json:"resolved_parent_key"`
	Kind      *string    `json:"kind"`
	Name      *string    `json:"name"`
	Start     *time.Time `json:"started_at"`
	End       *time.Time `json:"ended_at"`
	Duration  *float64   `json:"duration_seconds"`
	Status    *string    `json:"status"`
	Error     *string    `json:"error"`
	Tokens    *int64     `json:"total_tokens"`
}

type ExternalTraceRow struct {
	ExternalStep
	Hash string         `json:"payload_hash"`
	Raw  map[string]any `json:"raw_data"`
}

type ExternalObservation struct {
	Source, Hash, Dialect string
	Steps                 []ExternalTraceRow
	Issues                []string
}

var (
	externalHTTP = regexp.MustCompile(`https?://[^\s<>"']+`)
	secretParam  = regexp.MustCompile(`(?i)token|secret|signature|credential|authorization|api.?key|^sig$`)
)

func safeExternalText(value string) string {
	return traceText(externalHTTP.ReplaceAllStringFunc(value, func(link string) string {
		u, err := url.Parse(link)
		if err != nil || u.User != nil {
			return "[redacted URL]"
		}
		for k := range u.Query() {
			if secretParam.MatchString(k) {
				return "[redacted URL]"
			}
		}
		return link
	}))
}

// Raw-step access uses this bounded, redacted projection, never the wire
// object. Business artifacts are kept separate from instrumentation.
func externalTraceData(v any, depth int) any {
	if depth > 12 {
		return "[truncated]"
	}
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		out := make(map[string]any, min(len(x), 256))
		for _, k := range keys[:min(len(keys), 256)] {
			key := safeExternalText(k)
			if utf8.RuneCountInString(key) > 256 {
				key = string([]rune(key)[:256])
			}
			switch strings.ToLower(k) {
			case "raw", "base64", "bytes", "proxy-authorization":
				out[key] = "[redacted]"
				continue
			}
			if traceSecret.MatchString(k) {
				out[key] = "[redacted]"
				continue
			}
			out[key] = externalTraceData(x[k], depth+1)
		}
		return out
	case []any:
		out := make([]any, min(len(x), 256))
		for i := range out {
			out[i] = externalTraceData(x[i], depth+1)
		}
		return out
	case string:
		t := strings.TrimSpace(x)
		if (strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")) && len(t) <= traceMaxChars*4 {
			var child any
			if json.Unmarshal([]byte(t), &child) == nil {
				encoded, _ := json.Marshal(externalTraceData(child, depth+1))
				return string(encoded)
			}
		}
		return safeExternalText(x)
	}
	return v
}

func externalStepText(v any, limit int) *string {
	s, _ := v.(string)
	if s == "" || utf8.RuneCountInString(s) > limit || strings.ContainsRune(s, 0) {
		return nil
	}
	return &s
}

func externalStepID(v any) *string {
	s := externalStepText(v, 512)
	if s == nil || safeExternalText(*s) != *s || strings.Contains(*s, "[REDACTED]") {
		return nil
	}
	return s
}

func externalInstant(v any) *time.Time {
	s, _ := v.(string)
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.Year() < 1 {
		return nil
	}
	t = t.UTC()
	return &t
}

func externalTokens(v any) *int64 {
	var s string
	switch x := v.(type) {
	case string:
		s = x
	case json.Number:
		s = string(x)
	default:
		return nil
	}
	if len(s) > 19 || s == "" || strings.Trim(s, "0123456789") != "" {
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

func stepKey(path []string, trace, id string) string {
	raw, _ := json.Marshal([]any{path, trace, id})
	return ExternalDigest(pyjson.Format(raw, true))
}

func externalMap(v any) map[string]any { m, _ := v.(map[string]any); return m }

func traceStep(path []string, trace, id string, raw map[string]any) ExternalStep {
	step := ExternalStep{Key: stepKey(path, trace, id), Path: path, Trace: trace, ID: id, Parent: externalStepID(raw["parent_step_id"]),
		Status: externalStepText(raw["status"], 64), Error: externalStepText(raw["error"], traceMaxChars), Start: externalInstant(raw["start_time"]), End: externalInstant(raw["end_time"]), Tokens: externalTokens(raw["total_tokens"])}
	var kind string
	switch raw["call_type"] {
	case "HOST":
		kind = "host"
	case "AGENT", json.Number("1"):
		kind = "agent"
	case "TOOL", json.Number("2"):
		kind = "tool"
	}
	if kind != "" {
		step.Kind = &kind
	}
	action := externalMap(raw["step_action"])
	for _, name := range []any{externalMap(action["tool_invocation"])["tool_name"], externalMap(action["agent_invocation"])["agent_name"], raw["name"]} {
		if step.Name = externalStepText(name, 512); step.Name != nil {
			break
		}
	}
	return step
}

func (c ExternalCarrier) Normalize() ExternalObservation {
	v := ExternalObservation{Source: c.Source, Dialect: "spec_v1"}
	if externalStepID(c.Source) == nil {
		v.Source = "redacted-carrier:" + ExternalDigest(c.Source)
	}
	data, err := pyjson.CompactASCII(c.Payload)
	v.Hash = ExternalDigest(data)
	if err != nil || strings.Contains(data, `\u0000`) {
		v.Issues = []string{"invalid_trace_json"}
		return v
	}
	if len(data) > ExternalTraceMaxBytes {
		v.Issues = []string{"trace_payload_limit"}
		return v
	}
	visited := 0
	sample, spec := false, false
	issue := func(s string) {
		if !slices.Contains(v.Issues, s) {
			v.Issues = append(v.Issues, s)
		}
	}
	var read func(map[string]any, []string)
	read = func(doc map[string]any, path []string) {
		if len(path) > 12 {
			issue("trace_depth_limit")
			return
		}
		trace := externalStepID(doc["trace_id"])
		items, ok := doc["steps"].([]any)
		if trace == nil || !ok {
			if len(path) == 0 {
				issue("invalid_trace_envelope")
			} else {
				issue("invalid_nested_trace")
			}
			return
		}
		for _, item := range items {
			visited++
			if visited > ExternalTraceMaxSteps {
				issue("trace_step_limit")
				return
			}
			raw := externalMap(item)
			id := externalStepID(raw["step_id"])
			if id == nil {
				issue("missing_step_identity")
				continue
			}
			if declared := externalStepID(raw["trace_id"]); declared != nil && *declared != *trace {
				issue("step_trace_mismatch")
				continue
			}
			if raw["step_action"] == nil && (raw["name"] != nil || raw["parameters"] != nil || raw["requests"] != nil || raw["step_type"] != nil || raw["error"] != nil || raw["call_type"] == "HOST") {
				sample = true
			} else {
				spec = true
			}
			var original strings.Builder
			if err := pyjson.SortedASCII(&original, raw); err != nil {
				issue("invalid_trace_json")
				continue
			}
			hash := ExternalDigest(original.String())
			safe := externalMap(externalTraceData(raw, 0))
			v.Steps = append(v.Steps, ExternalTraceRow{ExternalStep: traceStep(path, *trace, *id, safe), Hash: hash, Raw: safe})
			nested := externalMap(externalMap(externalMap(raw["step_action"])["agent_invocation"])["response_trace"])
			if len(nested) != 0 {
				read(nested, append(slices.Clone(path), *id))
			}
		}
	}
	read(externalMap(c.Payload), []string{})
	if sample {
		v.Dialect = "python_sample_v1"
		if spec {
			v.Dialect = "mixed_v1"
		}
	}
	return v
}

// Resolve only reported parents in the same trace and path. A missing
// parent or a cycle has no resolvable parent key.
func ResolveExternalParents(steps []ExternalTraceRow) {
	index := make(map[string]*ExternalStep, len(steps))
	for i := range steps {
		v := &steps[i].ExternalStep
		v.ParentKey = nil
		if v.Start != nil && v.End != nil && !v.End.Before(*v.Start) {
			d := v.End.Sub(*v.Start).Seconds()
			v.Duration = &d
		}
		index[v.Key] = v
	}
	visited := map[string]bool{}
	var resolve func(*ExternalStep) bool
	resolve = func(v *ExternalStep) bool {
		if good, ok := visited[v.Key]; ok {
			return good
		}
		visited[v.Key] = false
		if v.Parent != nil {
			k := stepKey(v.Path, v.Trace, *v.Parent)
			if p := index[k]; p != nil {
				if !resolve(p) {
					return false
				}
				v.ParentKey = &k
			}
		}
		visited[v.Key] = true
		return true
	}
	for _, v := range index {
		resolve(v)
	}
}

func (r ExternalTraceRow) Size() int {
	encoded, _ := json.Marshal(r.Raw)
	return len(pyjson.Format(encoded, true))
}

// A later GetTask can enrich a partial step but must not rewrite a fact
// already recorded under the same identity.
func (r ExternalTraceRow) Enrich(next ExternalTraceRow) (ExternalTraceRow, bool) {
	fields := func(v ExternalTraceRow) map[string]any {
		v.Hash = ""
		v.ParentKey = nil
		v.Duration = nil
		b, _ := json.Marshal(v)
		var data map[string]any
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		_ = dec.Decode(&data)
		return data
	}
	old := fields(r)
	var merge func(map[string]any, map[string]any) bool
	changed := false
	merge = func(a, b map[string]any) bool {
		for k, v := range b {
			if v == nil {
				continue
			}
			if a[k] == nil {
				a[k] = v
				changed = true
				continue
			}
			x, xok := a[k].(map[string]any)
			y, yok := v.(map[string]any)
			if xok && yok {
				if !merge(x, y) {
					return false
				}
			} else if !reflect.DeepEqual(a[k], v) {
				return false
			}
		}
		return true
	}
	if !merge(old, fields(next)) {
		return r, false
	}
	if !changed {
		return r, true
	}
	var result ExternalTraceRow
	data, err := json.Marshal(old)
	if err != nil || json.Unmarshal(data, &result) != nil {
		return r, false
	}
	result.Hash = next.Hash
	return result, true
}
