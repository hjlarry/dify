package usecase

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func TestChatStreamConversion(t *testing.T) {
	raw, err := os.ReadFile("../../../golden/streams/chat.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []Object
	if err = json.Unmarshal(raw, &want); err != nil || len(want) != 2 {
		t.Fatal(err)
	}
	for _, mode := range []string{"chat", "advanced-chat"} {
		t.Run(mode, func(t *testing.T) {
			turn := domain.Turn{Caller: domain.Caller{Mode: mode, Origin: "service-api"}, Message: "message-1", Conversation: "conversation-1", Task: "task-1", Created: time.Unix(1700000000, 0)}
			reply := run.Reply{ID: turn.Message, Conversation: turn.Conversation, Answer: "你好\n", Created: turn.Created, Metadata: json.RawMessage(`{"usage":{"total_tokens":5}}`)}
			var got []Object
			emit := func(kind string, data json.RawMessage) error {
				var frame Object
				if err := json.Unmarshal(data, &frame); err != nil {
					return err
				}
				if frame["event"] != kind {
					t.Fatal(kind, frame)
				}
				got = append(got, frame)
				return nil
			}
			if mode == "chat" {
				if err := Delta(turn, emit, reply.Answer); err != nil {
					t.Fatal(err)
				}
			} else {
				event, err := execution.Frame(run.Job{Execution: run.Execution{Task: turn.Task, Owner: run.RunOwner{Run: "run-1"}}}, "text_chunk", Object{"text": reply.Answer})
				if err != nil {
					t.Fatal(err)
				}
				event, err = execution.ChatFrame(&reply, event)
				if err != nil {
					t.Fatal(err)
				}
				if err = emit(event.Kind, event.Body); err != nil {
					t.Fatal(err)
				}
			}
			end, err := replyFrame(turn, reply, run.StreamEvent{}, true, Object{"usage": Object{"total_tokens": 5}})
			if err != nil {
				t.Fatal(err)
			}
			if err = Send(emit, end); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("stream converter returned %#v, want %#v", got, want)
			}
			// TaskStateMetadata also initializes these fields for a full live turn.
			live, err := ReplyFrame(turn, reply, run.StreamEvent{}, true)
			if err != nil {
				t.Fatal(err)
			}
			actual := live["metadata"].(Object)
			if !reflect.DeepEqual(actual, Object{"usage": Object{"total_tokens": float64(5)}, "retriever_resources": []any{}, "reasoning": Object{}}) {
				t.Fatal(actual)
			}
		})
	}
}

func TestPublicChatMetadata(t *testing.T) {
	reply := run.Reply{Metadata: json.RawMessage(`{"usage":{"total_tokens":7},"annotation_reply":{"score":1},"reasoning":{"answer":"ok"},"retriever_resources":[{"content":"public","score":1,"doc_metadata":"hidden","workspace_id":"private","document_version":"version"}]}`)}
	for _, origin := range []string{"web-app", "service-api", "debugger"} {
		got, err := Metadata(domain.Turn{Caller: domain.Caller{Origin: origin}}, reply)
		if err != nil {
			t.Fatal(err)
		}
		item := got["retriever_resources"].([]any)[0].(Object)
		if item["content"] != "public" || item["document_version"] != "version" || got["reasoning"].(Object)["answer"] != "ok" {
			t.Fatal(got)
		}
		if origin == "web-app" {
			if item["doc_metadata"] != nil || item["workspace_id"] != nil || item["segment_id"] != "" || got["usage"] != nil || got["annotation_reply"] != nil {
				t.Fatal(got)
			}
		} else if got["usage"] == nil || item["workspace_id"] != "private" {
			t.Fatal(got)
		}
	}
}
