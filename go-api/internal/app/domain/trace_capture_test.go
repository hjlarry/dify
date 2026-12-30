package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTraceCaptureIdentity(t *testing.T) {
	const run = "10000000-0000-0000-0000-000000000001"
	origin := TraceOrigin{Kind: "message", Source: "20000000-0000-0000-0000-000000000002"}
	const policy = `{"tracing_provider":"langsmith","capture_content":true,"enabled":true}`
	s, err := FreezeTrace(origin, run, "", policy, map[string]json.RawMessage{"langsmith": []byte("{}")})
	if err != nil || !s.Agent || !s.Content || !s.CallContent || s.Session != origin.Source || s.Revision != "af909748c3c127c3ab22d702b19f107773c4fac748a14fb3472bec621be2886c" {
		t.Fatal(s, err)
	}
	top, err := s.Open(TraceAttempt{Agent: "agent"}, nil)
	if err != nil || top.ID != "aac4a067-0741-5d9e-b4fa-8d6afb97b3c8" || top.Parent != "5455d98fbfbc194a" || top.Span != "074a829014f46df7" {
		t.Fatal(top, err)
	}
	node, err := s.Open(TraceAttempt{Node: "30000000-0000-0000-0000-000000000003", Attempt: 2}, nil)
	if err != nil || node.ID != "b1647974-f247-5421-affc-8993af7d71bf" || node.Parent != "d88e57f3d9d2d4a5" {
		t.Fatal(node, err)
	}
	a := TraceAttempt{Agent: "child", Parent: node.ID, Call: "nested"}
	child, err := s.Open(a, &node)
	if err != nil || child.ID != "dbc5460d-391d-5ea8-a65c-3854f71295ba" || child.Span != "ce7bd97db03e865d" || child.Parent != node.Span {
		t.Fatal(child, err)
	}
	if _, err = s.Open(a, &top); err != ErrTraceParent {
		t.Fatal(err)
	}
	received := child
	received.Final = true
	if !child.Matches(received) {
		t.Fatal("final replay")
	}
	received.Agent = "other"
	if child.Matches(received) {
		t.Fatal("agent substitution")
	}
	s.State = "exporting"
	if _, err = s.Open(a, &node); err != ErrTraceClosed {
		t.Fatal(err)
	}
}

func TestTraceCaptureDisabled(t *testing.T) {
	o := TraceOrigin{Session: strings.Repeat("测", 260)}
	for _, policy := range []string{"bad", "null", "{}", `{"enabled":1}`, `{"enabled":true,"tracing_provider":"missing"}`} {
		s, err := FreezeTrace(o, "", "", policy, nil)
		if err != nil || s.State != "not_collected" || s.Content || s.Agent || s.Provider != "" || string(s.Config) != "{}" || len([]rune(s.Session)) != 255 {
			t.Fatal(s, err)
		}
		if s.CallEnabled != (strings.Contains(policy, "missing")) {
			t.Fatal(s)
		}
	}
}
