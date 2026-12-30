package commercial

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type cleanupBilling struct {
	expires  map[string]int64
	fail     string
	requests [][]string
}

func (b *cleanupBilling) CleanupExemptions(context.Context) ([]string, error) {
	if b.fail == "list" {
		return nil, errors.New("list unavailable")
	}
	return []string{"protected"}, nil
}
func (b *cleanupBilling) SandboxExpirations(_ context.Context, ids []string) (map[string]int64, error) {
	b.requests = append(b.requests, ids)
	if b.fail == "plans" {
		return nil, errors.New("plans unavailable")
	}
	return b.expires, nil
}

func TestHistoryPolicy(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	cutoff := now.AddDate(0, 0, -21).Unix()
	b := &cleanupBilling{expires: map[string]int64{"protected": -1, "future": now.Unix() + 1, "never": -1, "old": cutoff - 1, "edge": cutoff, "recent": cutoff + 1, "invalid": 0}}
	inputs := []string{"protected", "never", "never", "", "old", "edge", "recent", "future", "unknown", "invalid"}
	p, err := NewHistoryPolicy(ctx, "CLOUD", b, 21)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []HistoryKind{MessageHistory, WorkflowHistory} {
		got, err := p.Eligible(ctx, kind, inputs, now.In(time.FixedZone("test", -8*3600)))
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range inputs {
			if want := id == "old" || id == "never" || id == "edge" && kind == WorkflowHistory; got[id] != want {
				t.Fatal(kind, id, got)
			}
		}
	}
	if len(b.requests) != 2 || !reflect.DeepEqual(b.requests[0], append([]string{"never"}, inputs[4:]...)) {
		t.Fatal(b.requests)
	}
	z, err := NewHistoryPolicy(ctx, "CLOUD", b, 0)
	if err != nil {
		t.Fatal(err)
	}
	zero, err := z.Eligible(ctx, WorkflowHistory, inputs, now)
	if err != nil || !zero["future"] || zero["unknown"] {
		t.Fatal(zero, err)
	}
	msg, err := z.Eligible(ctx, MessageHistory, inputs, now)
	if err != nil || msg["future"] || !msg["recent"] {
		t.Fatal(msg, err)
	}
	b.fail = "plans"
	if got, err := p.Eligible(ctx, WorkflowHistory, inputs, now); err == nil || len(got) > 0 {
		t.Fatal(got, err)
	}
	b.fail = "list"
	for _, edition := range []string{"CLOUD", "typo"} {
		if _, err := NewHistoryPolicy(ctx, edition, b, 21); err == nil {
			t.Fatal("accepted incomplete policy", edition)
		}
	}
	for _, edition := range []string{"ENTERPRISE", "COMMUNITY"} {
		local, err := NewHistoryPolicy(ctx, edition, nil, 21)
		if err != nil {
			t.Fatal(err)
		}
		got, err := local.Eligible(ctx, MessageHistory, inputs, now)
		if err != nil || !got["recent"] || !got["protected"] || got[""] {
			t.Fatal(got, err)
		}
	}
	if got, err := (HistoryPolicy{}).Eligible(ctx, MessageHistory, inputs, now); err == nil || len(got) > 0 {
		t.Fatal("empty policy accepted")
	}
}
