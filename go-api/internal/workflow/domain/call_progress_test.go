package domain

import (
	"strings"
	"testing"
)

func TestCallProgressLog(t *testing.T) {
	link := "[csv](https://files.example/files/agent-call/download?ticket=.prefix-" + strings.Repeat("ab_CD.7-", 32) + "&format=csv)"
	original := link + " and " + link + " done"
	expected := CallLogValue(original)
	if strings.Count(expected.(string), "[redacted]") != 2 {
		t.Fatal(expected)
	}
	for i := 0; i <= len(original); i++ {
		a := NewProgressLog().Add(original[:i])
		b := a.Add(original[i:])
		if a.Text+b.Text != expected {
			t.Fatalf("split %d: %s%s", i, a.Text, b.Text)
		}
	}
	v := NewProgressLog().Add(strings.Repeat("字", 16384)).Add("secret")
	if v.Text != "[truncated]" || v.Add("unseen").Text != "" {
		t.Fatal(v)
	}
	if v = NewProgressLog().Replay([]byte(`{"text":"oops","_native_log_remaining":10}`)); v.Remaining != 0 {
		t.Fatal(v)
	}
}

func TestCallProgressOrder(t *testing.T) {
	for _, tc := range []struct {
		anchor, end string
		want        bool
	}{
		{"9-15", "10-0", true}, {"12-2", "12-1", false}, {"12-123", "12-901", true},
		{"10", "9", false}, {"10", "2-a", true}, {"opaque", "old", true},
	} {
		text, ok := CallProgress([]CallDelta{{ID: tc.end, Text: "hi"}}, tc.anchor)
		if ok != tc.want || ok && text != "hi" {
			t.Error(tc, text)
		}
	}
}
