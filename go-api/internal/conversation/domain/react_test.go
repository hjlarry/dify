package domain

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// Reference captured from 1.21.1 CotAgentOutputParser with one Unicode
// character per plugin chunk. Exercise every possible single cut too.
func TestReactStreamParity(t *testing.T) {
	raw, err := os.ReadFile("testdata/legacy-react.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Source, Text string
		Actions      []Action
	}
	if err = json.Unmarshal(raw, &cases); err != nil || len(cases) != 14 {
		t.Fatal(err)
	}
	for _, test := range cases {
		run := func(chunks []string) {
			var p ReactParser
			var reply strings.Builder
			for _, chunk := range chunks {
				reply.WriteString(p.Feed(chunk))
			}
			reply.WriteString(p.Finish())
			if reply.String() != test.Text || len(test.Actions) == 0 != (p.Action == nil) {
				t.Fatalf("%q: got %q %+v want %q %+v", test.Source, reply.String(), p.Action, test.Text, test.Actions)
			}
			if p.Action != nil && (p.Action.Name != test.Actions[0].Name || p.Action.Text() != test.Actions[0].Text()) {
				t.Fatalf("%q: %+v", test.Source, p.Action)
			}
		}
		run(strings.Split(test.Source, ""))
		for i := range test.Source {
			run([]string{test.Source[:i], test.Source[i:]})
		}
	}
}
func TestReactPartialAction(t *testing.T) {
	var p ReactParser
	if got := p.Feed("Thought: hi\nAction: {\"tool\":"); got != " hi\n " || p.Action != nil {
		t.Fatal(got, p.Action)
	}
	if got := p.Finish(); got != "{\"tool\":" || p.Action != nil || p.Finish() != "" {
		t.Fatal(got, p.Action)
	}
	if got := pyjson.Format([]byte(`{"q":"中文:,\"\\","x":1,"lang":"你好"}`), true); got != `{"q": "\u4e2d\u6587:,\"\\", "x": 1, "lang": "\u4f60\u597d"}` {
		t.Fatal(got)
	}
}
