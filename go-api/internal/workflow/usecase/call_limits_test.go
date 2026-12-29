package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

type callPlans struct {
	commercial.CommunityPorts
	plan    string
	failure bool
}

func (p callPlans) Plans(_ context.Context, ids []string) (map[string]string, error) {
	values := map[string]string{ids[0]: p.plan}
	if p.failure {
		return values, errors.New("billing unavailable")
	}
	return values, nil
}

func TestAgentCallPlanLimits(t *testing.T) {
	l := DefaultCallLimits()
	ctx := t.Context()
	if l.Slots(ctx, "t", false, nil) != 4 {
		t.Fatal("self hosted")
	}
	for name, want := range map[string]int{"sandbox": 2, "professional": 4, "team": 8, "unknown": 2, "": 2} {
		if v := l.Slots(ctx, "t", true, callPlans{plan: name}); v != want {
			t.Fatal(name, v)
		}
	}
	l.Plans = map[string]int{"a": 5, "b": 13}
	if l.Slots(ctx, "t", true, callPlans{plan: "b", failure: true}) != 5 || l.Slots(ctx, "t", true, nil) != 5 {
		t.Fatal("plan floor")
	}
	l.Plans = map[string]int{}
	if l.Slots(ctx, "t", true, nil) != 1 {
		t.Fatal("empty plan mapping")
	}
}
