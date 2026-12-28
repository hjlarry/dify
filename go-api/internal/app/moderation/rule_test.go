package moderation

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

const config = `{"enabled":true,"type":"keywords","config":{"keywords":" \r\n BAD  \n恶意\r\n","inputs_config":{"enabled":true,"preset_response":"question"},"outputs_config":{"enabled":true,"preset_response":"reply"}}}`

func rule(t *testing.T, check Check) Rule {
	t.Helper()
	raw := config
	if check != nil {
		raw = strings.Replace(config, "keywords", "openai_moderation", 1)
	}
	r, err := Parse([]byte(raw), Limits{Buffer: 3, Segment: 4}, check)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestKeywordSegments(t *testing.T) {
	ctx := t.Context()
	r := rule(t, nil)
	for q, want := range map[string]string{"  ": "", "BaD": "question", "很多恶意": "question"} {
		if got, err := r.Input(ctx, nil, nil, q); err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	if got, err := r.Input(ctx, map[string]any{"x": []any{"Bad"}}, nil, ""); err != nil || got != "question" {
		t.Fatal(got, err)
	}
	if got, err := r.Complete(ctx, "123恶意"); err != nil || got != "reply" {
		t.Fatal(got, err)
	}
	o := r.Stream("")
	for _, test := range []struct {
		in, want string
		replace  bool
	}{{"你", "", false}, {"好呀", "你好呀", false}, {"b", "", false}, {"aD", "reply", true}, {"ignored", "", false}} {
		text, replace, err := o.Append(ctx, test.in)
		if err != nil || text != test.want || replace != test.replace {
			t.Fatal(text, replace, err)
		}
	}
	o = r.Stream("一个恶")
	if _, _, err := o.Append(ctx, "意"); err != nil {
		t.Fatal(err)
	}
	if text, replace, err := o.Flush(ctx); err != nil || !replace || text != "reply" {
		t.Fatal(text, replace, err)
	}
}
func TestEvaluationLifecycle(t *testing.T) {
	var checks []string
	ctx := t.Context()
	r := rule(t, func(_ context.Context, s string) (bool, error) {
		checks = append(checks, s)
		if s == "error" {
			return false, errors.New("provider details")
		}
		return s == "!?", nil
	})
	if got, err := r.Input(ctx, map[string]any{"x": true, "y": 42}, []string{"y", "x"}, "query"); err != nil || got != "" {
		t.Fatal(got, err)
	}
	if got, err := r.Complete(ctx, "中文测试!?"); err != nil || got != "reply" {
		t.Fatal(got, err)
	}
	o := r.Stream("prefix")
	if got, _, err := o.Append(ctx, "abc"); err != nil || got != "abc" {
		t.Fatal(got, err)
	}
	if got, _, err := o.Append(ctx, "xy"); err != nil || got != "" {
		t.Fatal(got, err)
	}
	if got, _, err := o.Flush(ctx); err != nil || got != "xy" {
		t.Fatal(got, err)
	}
	if got, _, err := o.Append(ctx, "error"); err != ErrUnavailable || got != "" {
		t.Fatal(got, err)
	}
	if _, _, err := o.Append(ctx, "retry"); err != ErrUnavailable {
		t.Fatal(err)
	}
	if _, _, err := o.Flush(ctx); err != ErrUnavailable {
		t.Fatal(err)
	}
	if !slices.Equal(checks, []string{"42\nTrue\nquery", "中文测试", "!?", "abc", "xy", "error"}) {
		t.Fatal(checks)
	}
}
func TestConfig(t *testing.T) {
	for _, bad := range []string{strings.Replace(config, "keywords", "other", 1), strings.Replace(config, "keywords", "openai_moderation", 1), strings.Replace(config, "BAD", strings.Repeat("k", 10001), 1), strings.Replace(config, "BAD", strings.Repeat("a\\n", 101), 1), strings.Replace(config, "question", "", 1), strings.Replace(config, "question", strings.Repeat("字", 101), 1), strings.Replace(config, `true,"preset`, `null,"preset`, 1)} {
		if _, err := Parse([]byte(bad), Limits{}, nil); err != ErrUnavailable {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{"", "null", "{}", `{"enabled":false,"config":true}`} {
		r, err := Parse([]byte(raw), Limits{}, nil)
		if err != nil || r.HasOutput() {
			t.Fatal(raw, err)
		}
	}
}
