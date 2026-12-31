package conversation_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func (h *host) classic(strategy string) {
	h.t.Helper()
	id := h.legacy("agent-chat", "你好 {{name}}")
	h.exec("UPDATE app_model_configs SET agent_mode=$2 WHERE id=$1", id, `{"enabled":true,"strategy":"`+strategy+`","max_iteration":1,"tools":[{"enabled":true,"provider_type":"builtin","provider_id":"langgenius/demo/demo","tool_name":"lookup","tool_parameters":{"fixed":"configured"}}]}`)
	h.credentials()
}

func lookupDeclaration(w http.ResponseWriter) {
	params := []any{obj{"name": "query", "type": "string", "form": "llm", "required": true}, obj{"name": "fixed", "type": "string", "form": "form"}}
	tool := obj{"identity": obj{"name": "lookup", "label": obj{"en_US": "Lookup"}}, "description": obj{"llm": "Find"}, "parameters": params}
	mock.Reply(w, obj{"provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier, "declaration": obj{"identity": obj{"name": "demo"}, "tools": []any{tool}}})
}

func fcDelta(text string, args ...string) obj {
	d := mock.Delta(0, text, "tool_calls", obj{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5})
	m := d["delta"].(obj)["message"].(obj)
	calls := []any{}
	for i, arg := range args {
		calls = append(calls, obj{"id": string(rune('a' + i)), "type": "function", "function": obj{"name": "lookup", "arguments": arg}})
	}
	m["tool_calls"], m["opaque_body"] = calls, obj{"private": "never expose"}
	return d
}

func TestClassicAgentFunctions(t *testing.T) {
	var n, tools atomic.Int32
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		data, _ := c.Body["data"].(obj)
		switch c.Path {
		case "management/tool":
			lookupDeclaration(w)
		case "dispatch/tool/invoke":
			i := tools.Add(1)
			p := data["tool_parameters"].(obj)
			want := string(rune('A' + i - 1))
			if p["query"] != want || p["fixed"] != "configured" || c.Body["message_id"] == "" || c.Body["conversation_id"] == "" {
				t.Error(p)
			}
			mock.Send(w, obj{"type": "text", "message": obj{"text": "result " + want}})
			if i == 2 {
				mock.Send(w, obj{"type": "blob", "message": obj{"blob": "YWJj"}, "meta": obj{"filename": "data.txt", "mime_type": "text/plain"}})
			}
		case "dispatch/llm/invoke":
			msgs := data["prompt_messages"].([]any)
			defs := data["tools"].([]any)
			if data["stream"] != false {
				t.Error("unexpected streaming call")
			}
			switch n.Add(1) {
			case 1:
				b, _ := json.Marshal(defs)
				if len(defs) != 1 || strings.Contains(string(b), "fixed") || !strings.Contains(string(b), "query") {
					t.Error(defs)
				}
				mock.Send(w, fcDelta("检查", `{"query":"A"}`, `{"query":"B"}`))
			case 2, 3:
				if len(msgs) < 5 {
					t.Error(msgs)
					return false
				}
				x, y := msgs[3].(obj), msgs[4].(obj)
				if x["tool_call_id"] != "a" || x["content"] != "result A" || y["tool_call_id"] != "b" || !strings.HasPrefix(y["content"].(string), "result Btext='/files/tools/") {
					t.Error(msgs)
				}
				if n.Load() == 2 && (len(defs) != 0 || msgs[2].(obj)["opaque_body"] == nil) || n.Load() == 3 && (len(defs) != 1 || msgs[2].(obj)["opaque_body"] != nil) {
					t.Error(defs, msgs)
				}
				mock.Send(w, mock.Delta(0, "完成", "stop", obj{"prompt_tokens": 6, "completion_tokens": 1, "total_tokens": 7}))
			default:
				t.Error("extra call")
			}
		default:
			return false
		}
		return true
	})
	h.classic("function_call")
	checkApp := h.applicationExports()
	checkActivity := h.activityQueue()
	b := chatBody()
	b["response_mode"] = "streaming"
	events := h.stream(chatPath, b)
	checkActivity(map[string]int{"dify.tool.execution": 2, "dify.message.run": 1})
	checkApp(3)
	raw, _ := json.Marshal(events)
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e["event"].(string))
	}
	if strings.Join(kinds, ",") != "agent_thought,agent_message,agent_thought,message_file,agent_thought,agent_thought,agent_message,agent_thought,message_end" || strings.Contains(string(raw), "never expose") {
		t.Fatal(events)
	}
	if events[2]["tool"] != "lookup;lookup" || events[4]["message_files"].([]any)[0] != events[3]["id"] || !strings.Contains(events[3]["url"].(string), "/files/tools/") || events[8]["metadata"].(obj)["usage"].(obj)["total_tokens"] != float64(12) {
		t.Fatal(events)
	}
	conv := events[0]["conversation_id"].(string)
	page := h.json("GET", "/v1/messages?user=visitor&conversation_id="+conv, nil, 200)
	item := page["data"].([]any)[0].(obj)
	if item["answer"] != "检查\n完成" || len(item["agent_thoughts"].([]any)) != 2 || len(item["message_files"].([]any)) != 1 {
		t.Fatal(item)
	}
	b["conversation_id"], b["response_mode"] = conv, "blocking"
	if r := h.json("POST", chatPath, b, 200); r["answer"] != "完成" || n.Load() != 3 || tools.Load() != 2 || h.count("go_message_tasks") != 0 {
		t.Fatal(r)
	}
}

func TestClassicAgentReact(t *testing.T) {
	var n, tools atomic.Int32
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		data, _ := c.Body["data"].(obj)
		switch c.Path {
		case "management/tool":
			lookupDeclaration(w)
		case "dispatch/model/schema":
			mock.Send(w, obj{"model_schema": obj{"model": "test-chat", "model_type": "llm", "features": []string{}, "model_properties": obj{"mode": "chat", "context_size": 8192}}})
		case "dispatch/tool/invoke":
			tools.Add(1)
			if p := data["tool_parameters"].(obj); p["query"] != "上海" || p["fixed"] != "configured" {
				t.Error(p)
			}
			mock.Send(w, obj{"type": "text", "message": obj{"text": "上海晴"}})
		case "dispatch/llm/invoke":
			msgs := data["prompt_messages"].([]any)
			if data["stream"] != true || len(data["tools"].([]any)) != 0 {
				t.Error("bad ReAct declaration")
			}
			parts := []string{"Thought: 天气\nAct", "ion: {\"action\":\"lookup\",\"action_input\":\"上海\"}"}
			if n.Add(1) == 2 {
				if len(msgs) != 4 || !strings.Contains(msgs[2].(obj)["content"].(string), "Observation: 上海晴") || msgs[3].(obj)["content"] != "continue" {
					t.Error(msgs)
				}
				parts = []string{`Action: {"action":"Final Ans`, `wer","action_input":"晴朗"}`}
			}
			mock.Send(w, mock.Delta(0, parts[0], "", nil))
			mock.Send(w, mock.Delta(1, parts[1], "stop", obj{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5}))
		default:
			return false
		}
		return true
	})
	h.classic("react")
	b := chatBody()
	b["response_mode"] = "streaming"
	events := h.stream(chatPath, b)
	var visible string
	for _, e := range events {
		if text, ok := e["answer"].(string); ok {
			visible += text
		}
	}
	if !strings.Contains(visible, "天气") || !strings.HasSuffix(visible, "晴朗") || strings.Contains(visible, "action") || n.Load() != 2 || tools.Load() != 1 {
		t.Fatal(events)
	}
	page := h.json("GET", "/v1/messages?user=visitor&conversation_id="+events[0]["conversation_id"].(string), nil, 200)
	item := page["data"].([]any)[0].(obj)
	if item["answer"] != "晴朗" || len(item["agent_thoughts"].([]any)) != 2 {
		t.Fatal(item)
	}
}

func TestClassicAgentLimits(t *testing.T) {
	var n, tools atomic.Int32
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		switch c.Path {
		case "management/tool":
			lookupDeclaration(w)
		case "dispatch/tool/invoke":
			tools.Add(1)
			mock.Send(w, obj{"type": "text", "message": obj{"text": "ok"}})
		case "dispatch/llm/invoke":
			switch n.Add(1) {
			case 1, 2:
				mock.Send(w, fcDelta("查", `{"query":"1"}`))
			case 3:
				mock.Send(w, fcDelta("查", `{"query":`))
			default:
				return false
			}
		default:
			return false
		}
		return true
	})
	h.classic("function_call")
	for _, want := range []string{"maximum iteration limit of 1", "Completion request failed."} {
		r := h.json("POST", chatPath, chatBody(), 400)
		if !strings.Contains(r["message"].(string), want) || tools.Load() != 1 || h.count("go_message_tasks") != 0 {
			t.Fatal(r, tools.Load())
		}
	}
	h.exec("UPDATE app_model_configs SET sensitive_word_avoidance=$2 WHERE app_id=$1", h.req.App, sensitive)
	b := chatBody()
	b["response_mode"] = "streaming"
	events := h.stream(chatPath, b)
	if len(events) != 2 || events[0]["answer"] != "已隐藏" {
		t.Fatal(events)
	}
	page := h.json("GET", "/v1/messages?user=visitor&conversation_id="+events[0]["conversation_id"].(string), nil, 200)
	raw, _ := json.Marshal(page)
	if strings.Contains(string(raw), "world") || !strings.Contains(string(raw), "已隐藏") {
		t.Fatal(page)
	}
}

func TestClassicAgentDatasets(t *testing.T) {
	var n atomic.Int32
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path != "dispatch/llm/invoke" {
			return false
		}
		data := c.Body["data"].(obj)
		defs := data["tools"].([]any)
		if n.Add(1) == 1 {
			if len(defs) != 1 {
				t.Error(defs)
				return false
			}
			fn := defs[0].(obj)
			if !strings.HasPrefix(fn["name"].(string), "dataset_") || fn["description"] != "DocsManual" {
				t.Error(fn)
			}
			d := fcDelta("", `{"query":"workflow"}`)
			call := d["delta"].(obj)["message"].(obj)["tool_calls"].([]any)[0].(obj)
			call["function"].(obj)["name"] = fn["name"]
			mock.Send(w, d)
			return true
		}
		msgs := data["prompt_messages"].([]any)
		last := msgs[len(msgs)-1].(obj)
		if last["role"] != "tool" || last["content"] != "workflow" {
			t.Error(last)
		}
		return false
	})
	h.credentials()
	id := h.legacy("agent-chat", "根据资料回答")
	ds := h.indexText("Manual", "workflow")
	other := h.indexText("Other", "workflow private")
	h.exec("UPDATE datasets SET description=$2 WHERE id=$1", ds, "Docs\r\nManual")
	settings, _ := json.Marshal(obj{"retrieval_model": "multiple", "datasets": obj{"datasets": []obj{{"dataset": obj{"id": ds, "enabled": true}}, {"dataset": obj{"id": other, "enabled": false}}}}})
	h.exec(`UPDATE app_model_configs SET dataset_configs=$2,retriever_resource='{"enabled":true}',agent_mode='{"enabled":true,"strategy":"function_call","max_iteration":1}' WHERE id=$1`, id, string(settings))
	reply := h.json("POST", chatPath, chatBody(), 200)
	sources := reply["metadata"].(obj)["retriever_resources"].([]any)
	if n.Load() != 2 || len(sources) != 1 || sources[0].(obj)["dataset_id"] != ds || h.count("dataset_queries") != 1 {
		t.Fatal(reply)
	}
}
