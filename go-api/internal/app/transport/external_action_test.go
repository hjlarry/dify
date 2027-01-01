package transport_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

const askTask = `{"id":"job","contextId":"thread","status":{"state":"TASK_STATE_INPUT_REQUIRED","message":{"role":"ROLE_AGENT","messageId":"q","taskId":"job","contextId":"thread","parts":[{"text":"Which city?"}]}},"artifacts":[{"artifactId":"partial","parts":[{"text":"ready"}]}]}`
const answerTask = `{"id":"job","contextId":"thread","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":"done","parts":[{"text":"Shanghai"}]}]}`

func (h *externalCallHost) wake(id string) {
	pgtest.Exec(h.t, h.db, "UPDATE external_agent_commands SET next_run_at=now() WHERE invocation_id=$1", id)
}

// spec: workspace-engine-selection/preserve-external-agents-across-a-switch
func TestExternalAgentCallSupplement(t *testing.T) {
	for _, mode := range []string{"answer", "lost-response", "abandoned-lease"} {
		t.Run(mode, func(t *testing.T) {
			var requested, answered, polls atomic.Int32
			h := newExternalCallHost(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/a2a+json")
				switch r.URL.Path {
				case "/api/message:send":
					var b struct {
						Message struct {
							ContextID, TaskID, MessageID string
							Parts                        []map[string]any
						}
					}
					if json.NewDecoder(r.Body).Decode(&b) != nil {
						t.Error("bad request")
						return
					}
					if requested.Add(1) == 1 {
						fmt.Fprintf(w, `{"task":%s}`, askTask)
						return
					}
					if b.Message.TaskID != "job" || b.Message.ContextID != "thread" || !strings.HasSuffix(b.Message.MessageID, ":3") || len(b.Message.Parts) != 1 || b.Message.Parts[0]["text"] != "Shanghai" {
						t.Errorf("bad continuation %v", b)
					}
					answered.Add(1)
					if mode == "lost-response" {
						http.Error(w, "unavailable", 503)
						return
					}
					fmt.Fprintf(w, `{"task":%s}`, answerTask)
				case "/api/tasks/job":
					if polls.Add(1) == 1 {
						fmt.Fprint(w, askTask)
					} else {
						fmt.Fprint(w, answerTask)
					}
				default:
					t.Error(r.URL.Path)
				}
			})
			ctx := t.Context()
			id := h.submit("weather", "")
			h.turn(id)
			runExternal(h.fixture)
			if r := h.turn(id); r.Status != "running" || r.LastState != "input-required" {
				t.Fatalf("input %s %s %s", r.Status, r.LastState, r.Reason)
			}
			path := h.draftCallLog()
			d := h.call("GET", path+"call_id="+id, "", 200)["detail"].(map[string]any)
			if d["status"] != "input_required" || d["status_details"].(map[string]any)["lifecycle_status"] != "running" || d["messages"].([]any)[1].(map[string]any)["type"] != "input_required" {
				t.Fatal("input action", d)
			}
			h.wake(id)
			runExternal(h.fixture)
			h.turn(id)
			_, page, err := h.flows.Runs.QueryCall(ctx, h.parent, id, 0)
			if err != nil || len(page.Items) != 2 || page.Items[0].Kind != "progress" || page.Items[1].Kind != "needs_input" {
				t.Fatal("action replay", page, err)
			}
			question, err := h.flows.Runs.WaitCall(ctx, h.parent, id, 0, nil)
			if err != nil || question.Kind != "actionable" || question.Sequence != 2 || !strings.Contains(string(question.Payload), "Which city?") {
				t.Fatal("question", question, err)
			}
			post := run.CallPost{Kind: "supplement", Question: question.Sequence, Key: "answer", Payload: "Shanghai"}
			for range 2 {
				if seq, err := h.flows.SupplementCall(ctx, h.parent, id, post); err != nil || seq != 3 {
					t.Fatal("answer sequence", seq, err)
				}
			}
			h.wake(id)
			if mode == "abandoned-lease" {
				c := claimExternal(h.fixture)
				if c.SupplementSequence != 3 {
					t.Fatal("missing reply reservation")
				}
				pgtest.Exec(t, h.db, "UPDATE external_agent_commands SET lease_until=now()-interval '1 second' WHERE invocation_id=$1", id)
			}
			runExternal(h.fixture)
			if mode == "lost-response" {
				h.wake(id)
				runExternal(h.fixture)
			}
			want := int32(1)
			if mode == "abandoned-lease" {
				want = 0
			}
			if r := h.turn(id); r.Status != "succeeded" || string(r.Output) != `"Shanghai"` || answered.Load() != want {
				t.Fatalf("result %s %s answers=%d", r.Status, r.Reason, answered.Load())
			}
		})
	}
}

func TestExternalAgentCallBlockedAction(t *testing.T) {
	for _, auth := range []bool{true, false} {
		t.Run(fmt.Sprint(auth), func(t *testing.T) {
			h := newExternalCallHost(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/a2a+json")
				if r.URL.Path != "/api/message:send" {
					t.Error("unexpected request")
					return
				}
				state := "INPUT_REQUIRED"
				if auth {
					state = "AUTH_REQUIRED"
				}
				fmt.Fprintf(w, `{"task":{"id":"job","contextId":"thread","status":{"state":"TASK_STATE_%s","message":{"role":"ROLE_AGENT","messageId":"a","parts":[{"text":"Action required"}],"metadata":{"supplementSupported":false,"authorizationUrl":"https://other.invalid/no"}}}}}`, state)
			})
			id := h.submit("question", "")
			h.turn(id)
			runExternal(h.fixture)
			state := h.turn(id)
			reason, kind := "external_input_unsupported", "input_unavailable"
			if auth {
				reason, kind = "external_auth_required", "authorization_required"
			}
			if state.WaitReason != reason || state.StopReason != reason || state.CanSupplement {
				t.Fatal(state.Status, state.Reason, state.WaitReason, state.StopReason)
			}
			path := h.draftCallLog()
			d := h.call("GET", path+"call_id="+id, "", 200)["detail"].(map[string]any)
			m := d["messages"].([]any)
			if m[len(m)-1].(map[string]any)["type"] != kind || strings.Contains(fmt.Sprint(d), "other.invalid") {
				t.Fatal(d)
			}
			if auth {
				d = h.call("GET", path+"call_id="+id+"&after_sequence=99", "", 200)["detail"].(map[string]any)
				a := d["status_details"].(map[string]any)["authorization"].(map[string]any)
				if d["status"] != "authorization_required" || a["path"] != nil || a["path_available"] != false || a["reason"] != "Action required" {
					t.Fatal("authorization", d)
				}
			}
			inbox, err := h.flows.Runs.PollCalls(t.Context(), h.parent, run.CallPoll{})
			if err != nil || len(inbox.Results) != 1 || inbox.Results[0].Kind != "actionable" {
				t.Fatal(inbox, err)
			}
			data := string(inbox.Results[0].Payload)
			if !strings.Contains(data, kind) || strings.Contains(data, "other.invalid") {
				t.Fatal(data)
			}
		})
	}
}
