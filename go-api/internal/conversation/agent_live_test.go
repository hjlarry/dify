package conversation_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// spec: agent-v2-conversation-runtime/download-delivered-files-from-a-parent-reply
// spec: agent-v2-conversation-runtime/show-the-configured-target-in-thinking
func TestAgentLiveHandoff(t *testing.T) {
	for _, from := range []string{"web-app", "debugger", "service-api"} {
		t.Run(from, func(t *testing.T) {
			h := newHost(t, greeting)
			h.credentials()
			target := h.callTarget(agentSoul)
			h.exec(`UPDATE agents SET icon_type='emoji',icon='📘',icon_background='#ffffff' WHERE id=$1`, target)
			config := parentConfig(target, false)
			if from == "debugger" {
				conv, v := h.debugAgent(false, config)
				h.req.Session, h.req.Conversation = "", conv
				h.req.AgentDraft = domain.AgentConfigTarget{Tenant: h.req.Tenant, User: h.req.User, Agent: v.Agent, Version: v.Snapshot, Kind: v.DraftKind}
			} else {
				id, v := h.nativeApp(config)
				h.publishAgent(id, v, 1)
				if from == "web-app" {
					h.req.Origin = from
					h.exec("UPDATE end_users SET type='web_app' WHERE id=$1", h.req.User)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			root := strings.ReplaceAll(uuid.NewString(), "-", "")
			started, ready, finish := h.liveBackend(ctx, root, target)
			frames := make(chan obj, 64)
			done := make(chan struct{})
			var generationErr error
			go func() {
				defer close(done)
				defer close(frames)
				_, generationErr = h.s.Generate(ctx, h.req, func(kind string, body json.RawMessage) error {
					var frame obj
					if err := json.Unmarshal(body, &frame); err != nil {
						return err
					}
					select {
					case frames <- frame:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				})
			}()
			defer func() { cancel(); <-done }()
			var req run.AgentRunRequest
			select {
			case req = <-started:
			case <-done:
				t.Fatal("launch", generationErr, <-frames)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			wf := h.s.Workflows
			token := agentLayer(req, "agent_call")["capability"].(string)
			parent, err := wf.OpenCalls(ctx, token, root)
			if err != nil {
				t.Fatal(err)
			}
			c := parentClient{host: h, owner: parent, native: root, capability: token, target: target}
			w, auth := c.claimTask("child", "查资料")
			c.bindChild(w, auth)
			ready <- struct{}{}
			var changes []obj
			var end obj
			var staged string
			var file obj
			for frame := range frames {
				if raw, _ := json.Marshal(frame); strings.Contains(string(raw), "private-file") || strings.Contains(string(raw), "/files/agent-call/download?ti") && frame["event"] != "message_end" {
					t.Fatal("parent exposed a transfer")
				}
				switch frame["event"] {
				case "agent_call":
					if frame["message_id"] != parent.Message || frame["conversation_id"] != parent.Conversation || frame["task_id"] == nil {
						t.Fatal("unscoped call")
					}
					changes = append(changes, frame["data"].(obj))
				case "agent_message":
					if file != nil {
						continue
					}
					put := func(name string) obj {
						upload := c.uploadTicket(auth, w.Record.Context, name, "text/plain", 10)
						return h.sendFile(upload, name, "text/plain", "document", 201)
					}
					staged = put("private.txt")["id"].(string)
					file = put("交付.txt")
					c.child(auth, "publish_artifact", obj{"reference": file["reference"]}, 200)
					if err = wf.Runs.FinishCall(ctx, w.CallPermit, run.CallTerminal{Key: "native:1", Status: "succeeded", Output: 7}); err != nil {
						t.Fatal(err)
					}
					result := c.op("wait", obj{"call_id": w.ID})
					if result["delivery_token"] == nil {
						t.Fatal("no receipt", result)
					}
					// Change visibility between the initial observation and completion.
					switch from {
					case "debugger":
						h.exec("UPDATE agents SET icon_type='image',icon=$2 WHERE id=$1", target, uuid.NewString())
					case "service-api":
						h.exec("UPDATE agents SET archived_at=now() WHERE id=$1", target)
					}
					receipt := obj{"call_id": w.ID, "delivery_token": result["delivery_token"]}
					finish <- obj{"output": "[已核对](/files/agent-call/download?ticket=private-file)", "session_snapshot": obj{"schema_version": 2, "layers": obj{"agent_call": obj{"run_id": root, "receipts": []obj{receipt}}}}}
				case "message_end":
					end = frame
				case "error":
					t.Fatal(frame)
				}
			}
			<-done
			if generationErr != nil || end == nil || file == nil {
				t.Fatal("unfinished", generationErr, len(changes), end != nil, file != nil)
			}
			if len(changes) != 2 {
				t.Fatal("expected running and completed calls", len(changes))
			}
			for i, d := range changes {
				if i == 1 && from == "service-api" {
					if d["target_name"] != nil || d["target_icon"] != nil {
						t.Fatal("archived target displayed")
					}
				} else {
					if d["target_name"] != "Research" {
						t.Fatal("target name missing")
					}
					if i == 1 && from == "debugger" {
						if d["target_icon"] != nil {
							t.Fatal("unavailable image exposed")
						}
					} else if icon, ok := d["target_icon"].(obj); !ok || icon["icon"] != "📘" {
						t.Fatal("target icon missing")
					}
				}
				if d["call_id"] != w.ID || d["status"] != []string{"running", "succeeded"}[i] {
					t.Fatal("bad call detail", d)
				}
				for _, k := range []string{"usage", "target_execution", "task_title", "third_party_trace", "previous_location", "error_message"} {
					if _, ok := d[k]; ok {
						t.Fatal("console field", k)
					}
				}
				if len(d["files"].([]any)) != i {
					t.Fatal("wrong files", d)
				}
			}
			for _, event := range changes[1]["messages"].([]any) {
				if event.(obj)["sequence"].(float64) <= changes[0]["next_sequence"].(float64) {
					t.Fatal("repeated prior exchange")
				}
			}
			delivered := changes[1]["files"].([]any)[0].(obj)
			raw, _ := json.Marshal([]any{changes, end})
			if delivered["reference"] != file["reference"] || delivered["download_url"] != nil || delivered["availability"] != nil || strings.Contains(string(raw), staged) || strings.Contains(string(raw), "private.txt") {
				t.Fatal("file scope", delivered)
			}
			if from == "service-api" {
				if files, ok := end["files"].([]any); !ok || len(files) != 0 {
					t.Fatal("API received a download")
				}
				return
			}
			cards, ok := end["files"].([]any)
			if !ok || len(cards) != 1 || cards[0].(obj)["related_id"] != file["id"] {
				t.Fatal("wrong live card", cards)
			}
			read := func(item obj) {
				h.readTicket(strings.TrimPrefix(item["url"].(string), wf.Knowledge.Files.BaseURL), "document")
			}
			read(cards[0].(obj))
			page, err := h.s.Messages(ctx, h.req.Caller, parent.Conversation, "", 10)
			if err != nil {
				t.Fatal(err)
			}
			items := page["data"].([]obj)
			if len(items) != 1 {
				t.Fatal("wrong conversation", len(items))
			}
			files := items[0]["message_files"].([]obj)
			if len(files) != 1 || files[0]["id"] != file["id"] {
				t.Fatal("wrong history card", files)
			}
			read(files[0])
			other := h.req.Caller
			other.User = uuid.NewString()
			if page, err = h.s.Messages(ctx, other, parent.Conversation, "", 10); err == nil && len(page["data"].([]obj)) != 0 {
				t.Fatal("history exposed to another user")
			}
		})
	}
}

func (h *host) liveBackend(ctx context.Context, root, target string) (<-chan run.AgentRunRequest, chan<- struct{}, chan<- obj) {
	t := h.t
	started := make(chan run.AgentRunRequest, 1)
	ready := make(chan struct{}, 1)
	finish := make(chan obj, 1)
	h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runs":
			var req run.AgentRunRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				return
			}
			started <- req
			_ = json.NewEncoder(w).Encode(run.AgentRun{ID: root, Status: "running"})
		case "/runs/" + root + "/events/sse":
			select {
			case <-ready:
			case <-ctx.Done():
				return
			}
			tool := obj{"event_kind": "function_tool_call", "part": obj{"part_kind": "tool-call", "tool_call_id": "delegate", "tool_name": "call_agent", "args": obj{"target_id": target}}}
			agentEvent(w, root, "1", "pydantic_ai_event", "", tool)
			agentEvent(w, root, "2", "pydantic_ai_event", "正在核对", obj{"event_kind": "part_start"})
			select {
			case final := <-finish:
				agentEvent(w, root, "3", "pydantic_ai_event", "", obj{"event_kind": "function_tool_result", "part": obj{"part_kind": "tool-return", "tool_name": "call_agent", "tool_call_id": "delegate", "content": "已完成"}})
				agentEvent(w, root, "4", "pydantic_ai_event", "[已核对](/files/agent-call/download?ti", obj{"event_kind": "part_delta"})
				agentEvent(w, root, "5", "pydantic_ai_event", "cket=private-file)", obj{"event_kind": "part_delta"})
				agentEvent(w, root, "6", "run_succeeded", "", final)
			case <-ctx.Done():
				return
			}
		default:
			w.WriteHeader(404)
		}
	})
	return started, ready, finish
}

func TestAgentLiveCursor(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	h.connectAgent(nil)
	c := h.temporaryClient(agentSoul)
	w := c.claimTemporary()
	p := c.owner
	h.exec(`INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,material_ids,status,created_at)
 SELECT gen_random_uuid(),$1,$2,$3,'temporary',gen_random_uuid(),n::text,'fp','[]','queued',now()+interval '1 second' FROM generate_series(1,100) n`, p.Tenant, p.ID, p.Root)
	h.exec(`INSERT INTO agent_call_messages(id,tenant_id,call_id,sequence,message_key,message_key_digest,fingerprint,kind,payload,created_at)
 SELECT gen_random_uuid(),$1,$2,n,n::text,n::text,'x','needs_input',jsonb_build_object('question',n::text),now() FROM generate_series(1,102) n`, p.Tenant, w.ID)
	seen := map[string]run.CallCursor{}
	read := func(actor run.Principal, n int) []run.CallThinking {
		t.Helper()
		ds, err := h.s.Workflows.Runs.MessageCallChanges(t.Context(), actor, p.Conversation, p.Message, seen)
		if err != nil || len(ds) != n {
			t.Fatal("cursor", len(ds), n, err)
		}
		for _, d := range ds {
			if d.TaskTitle != "" {
				t.Fatal("original title in current exchange")
			}
			seen[d.ID] = run.CallCursor{Summary: d.CallLogSummary, Next: d.Next}
		}
		return ds
	}
	actor := p.Principal
	actor.User = uuid.NewString()
	read(actor, 0)
	first := read(p.Principal, 101)[0]
	if first.ID != w.ID || len(first.Messages) != 100 || first.Next != 100 || !first.More {
		t.Fatal("first page", first.ID, first.Next)
	}
	last := read(p.Principal, 1)[0]
	if last.ID != w.ID || len(last.Messages) != 2 || last.Next != 102 || last.More || last.Messages[0].Sequence != 101 {
		t.Fatal("last page", last.ID, last.Next)
	}
	read(p.Principal, 0)
}

// spec: agent-v2-conversation-runtime/show-child-output-once-without-transfer-credentials
func TestAgentLiveProgress(t *testing.T) {
	for _, terminal := range []string{"succeeded", "failed"} {
		t.Run(terminal, func(t *testing.T) {
			h := newHost(t, greeting)
			c := h.parentClient()
			w, auth := c.claimFormatted("transfer", "查资料", "text")
			c.bindChild(w, auth)
			p, s := c.owner, h.s.Workflows.Runs
			ctx := t.Context()
			cursor := map[string]run.CallCursor{}
			changed := func() run.CallThinking {
				t.Helper()
				ds, err := s.MessageCallChanges(ctx, p.Principal, p.Conversation, p.Message, cursor)
				if err != nil || len(ds) != 1 {
					t.Fatal(err, len(ds))
				}
				d := ds[0]
				if raw, _ := json.Marshal(d); strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "tail-secret") {
					t.Fatal("leaked transfer credential")
				}
				cursor[d.ID] = run.CallCursor{Summary: d.CallLogSummary, Next: d.Next}
				return d
			}
			const expected = "CSV: /files/agent-call/download?ticket=[redacted] ready"
			parts := []string{"CSV: /files/agent-call/download?ti", "cket", "=", "private-head.", "private-tail", "tail-secret", " ready"}
			var delivered strings.Builder
			for i, text := range parts {
				err := s.AppendCallProgress(ctx, w.CallPermit, []run.CallDelta{{ID: fmt.Sprintf("%d-0", i+1), Text: text}})
				if err != nil {
					t.Fatal(err)
				}
				d := changed()
				if len(d.Messages) != 1 || d.Next != int32(i+1) {
					t.Fatal("increment", d.Next, len(d.Messages))
				}
				delivered.WriteString(d.Messages[0].Payload.(map[string]string)["text"])
			}
			if delivered.String() != expected {
				t.Fatal("display did not match redacted reply")
			}
			result := run.CallTerminal{Key: "native:1", Status: terminal}
			if terminal == "succeeded" {
				result.Output = strings.Join(parts, "")
			}
			if err := s.FinishCall(ctx, w.CallPermit, result); err != nil {
				t.Fatal(err)
			}
			final := changed()
			if len(final.Messages) != 0 || final.Status != terminal {
				t.Fatal("repeated progress on completion")
			}
			if terminal == "succeeded" && final.Output != expected || terminal == "failed" && !strings.Contains(fmt.Sprint(final.Output), expected) {
				t.Fatal("wrong completed reply")
			}
			page, err := s.MessageCalls(ctx, p.Principal, p.Conversation, []string{p.Message})
			if err != nil || len(page[p.Message]) != 1 || len(page[p.Message][0].Messages) != len(parts) {
				t.Fatal("history", err)
			}
			if raw, _ := json.Marshal(page); strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "tail-secret") {
				t.Fatal("credential in history")
			}
		})
	}
}
