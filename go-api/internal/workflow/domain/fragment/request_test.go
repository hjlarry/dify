package fragment

import (
	"encoding/json"
	"strings"
	"testing"
)

const sampleRequest = `{
 "instruction":"change text",
 "origin":{"x":0,"y":1},
 "nodes":[{"id":"s","type":"start","title":"你好 <&>","position":{"x":1,"y":2.5},"outputs":["text"],"data":{"api_key":"private-key"}}],
 "links":[],
 "previous_turns":[{"instruction":"private question","clarification":"private reply"}],
 "conversation_variables":[{"name":"x","value_type":"string","value":"private value"}],
 "draft":{"nodes":[{"id":"s","data":{"type":"start","code":"private code"},"protected":true}],"links":[{"source":"s","target":"e"}],"environment_variables":[{"name":"key","value_type":"string","value":"private secret"}]}
}`

func TestFragmentRequest(t *testing.T) {
	var body Object
	if err := decode([]byte(sampleRequest), &body); err != nil {
		t.Fatal(err)
	}
	r, err := ParseRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if r.Effort != "low" || len(r.Previous) != 1 || r.Draft == nil || !r.Draft.Nodes[0].Protected || r.Draft.Nodes[0].Data["code"] != "private code" || r.Draft.Links[0].Handle != "source" {
		t.Fatal("missing draft input")
	}
	canvas := jsonText(r.Canvas)
	if strings.Contains(canvas, "private") || strings.Contains(canvas, "change text") || !strings.Contains(canvas, `"distance":null`) || !strings.Contains(canvas, `"origin":{"x":0.0,"y":1.0}`) || !strings.Contains(canvas, "你好 <&>") {
		t.Fatal("canvas summary contract")
	}
	if len(contracts().Tools) != 19 || contracts().LookupGuidance == "" {
		t.Fatal("missing tool contract")
	}
	for _, entry := range []struct {
		key string
		v   any
	}{
		{"instruction", ""}, {"instruction", strings.Repeat("字", 3001)}, {"links", nil}, {"draft", Object{"nodes": []any{Object{"id": "", "data": Object{}}}, "links": []any{}}}, {"nodes", make([]any, 151)}, {"origin", Object{"x": "bad", "y": 0}}, {"previous_turns", make([]any, 7)},
	} {
		if err := json.Unmarshal([]byte(sampleRequest), &body); err != nil {
			t.Fatal(err)
		}
		body[entry.key] = entry.v
		if _, err := ParseRequest(body); err == nil {
			t.Error("accepted malformed", entry.key)
		}
	}
}
