// Package moderation enforces a single published app's input and output rules.
package moderation

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

var ErrUnavailable = errtext.New("This message can’t be processed right now. Please try again later.")

type Check func(context.Context, string) (bool, error)
type Limits struct{ Buffer, Segment int }
type Rule struct {
	input, output string
	keywords      []string
	check         Check
	external      bool
	limits        Limits
}
type phase struct {
	Enabled *bool
	Preset  string `json:"preset_response"`
}

func (p phase) valid() bool {
	return p.Enabled != nil && (!*p.Enabled || p.Preset != "" && utf8.RuneCountInString(p.Preset) <= 100)
}

// Parse requires a valid backend and explicit switches for both phases when
// a rule is active. An inactive rule deliberately ignores old editor state.
func Parse(raw json.RawMessage, limits Limits, check Check) (Rule, error) {
	rule, err := parseConfig(raw)
	if err != nil {
		return Rule{}, err
	}
	if rule.external {
		if check == nil {
			return Rule{}, ErrUnavailable
		}
		rule.check = check
	}
	if limits.Buffer <= 0 {
		limits.Buffer = 300
	}
	if limits.Segment <= 0 {
		limits.Segment = 2000
	}
	rule.limits = limits
	return rule, nil
}

// Validate checks settings while saving an editor form. The provider
// client is bound only when an execution starts.
func Validate(raw json.RawMessage) error {
	_, err := parseConfig(raw)
	return err
}

func parseConfig(raw json.RawMessage) (Rule, error) {
	var rule Rule
	var header struct {
		Enabled bool
		Type    string
		Config  json.RawMessage
	}
	if len(raw) == 0 {
		return rule, nil
	}
	if json.Unmarshal(raw, &header) != nil {
		return rule, ErrUnavailable
	}
	if !header.Enabled {
		return rule, nil
	}
	var cfg struct {
		Input    phase `json:"inputs_config"`
		Output   phase `json:"outputs_config"`
		Keywords string
	}
	if json.Unmarshal(header.Config, &cfg) != nil || !cfg.Input.valid() || !cfg.Output.valid() || !*cfg.Input.Enabled && !*cfg.Output.Enabled {
		return rule, ErrUnavailable
	}
	switch header.Type {
	case "keywords":
		if cfg.Keywords == "" || utf8.RuneCountInString(cfg.Keywords) > 10000 {
			return rule, ErrUnavailable
		}
		for row := range strings.SplitSeq(cfg.Keywords, "\n") {
			if key := strings.TrimSpace(row); key != "" {
				rule.keywords = append(rule.keywords, strings.ToLower(key))
			}
		}
		if len(rule.keywords) > 100 {
			return Rule{}, ErrUnavailable
		}
	case "openai_moderation":
		rule.external = true
	default:
		return rule, ErrUnavailable
	}
	if *cfg.Input.Enabled {
		rule.input = cfg.Input.Preset
	}
	if *cfg.Output.Enabled {
		rule.output = cfg.Output.Preset
	}
	return rule, nil
}

func (r Rule) flagged(ctx context.Context, values []string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if r.check != nil {
		flagged, err := r.check(ctx, strings.Join(values, "\n"))
		if err != nil {
			return false, ErrUnavailable
		}
		return flagged, nil
	}
	for _, value := range values {
		lower := strings.ToLower(value)
		for _, key := range r.keywords {
			if strings.Contains(lower, key) {
				return true, nil
			}
		}
	}
	return false, nil
}

// Input returns an empty string for approval or the configured direct reply.
// Preserve form order for plugins, and always check any additional input keys.
func (r Rule) Input(ctx context.Context, fields engine.Fields, order []string, query string) (string, error) {
	if r.input == "" {
		return "", nil
	}
	remaining := maps.Clone(fields)
	values := make([]string, 0, len(fields)+1)
	for _, key := range append(slices.Clone(order), slices.Sorted(maps.Keys(fields))...) {
		value, ok := remaining[key]
		if !ok {
			continue
		}
		delete(remaining, key)
		v, err := engine.NewValue(value)
		if err != nil {
			return "", ErrUnavailable
		}
		values = append(values, v.Diagnostic())
	}
	if query != "" {
		values = append(values, query)
	}
	flagged, err := r.flagged(ctx, values)
	if !flagged {
		return "", err
	}
	return r.input, nil
}

func (r Rule) HasInput() bool  { return r.input != "" }
func (r Rule) HasOutput() bool { return r.output != "" }
