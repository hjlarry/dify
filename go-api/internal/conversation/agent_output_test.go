package conversation_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestAgentWorkflowOutputFiles(t *testing.T) {
	for _, scenario := range []string{"uploaded", "different-producer", "resume", "legacy-array"} {
		t.Run(scenario, func(t *testing.T) {
			foreign := scenario == "different-producer"
			resume := scenario == "resume"
			h := newHost(t, greeting)
			h.credentials()
			job := `{"workflow_prompt":"Do it","declared_outputs":[{"name":"report","type":"file"}]}`
			if scenario == "legacy-array" {
				job = `{"workflow_prompt":"Do it"}`
			}
			h.singleAgent(parentConfig(h.callTarget(agentSoul), false), job)
			native := strings.ReplaceAll(uuid.NewString(), "-", "")
			caps, refs := make(chan string, 1), make(chan string, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/runs":
					var req run.AgentRunRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					capability, _ := agentLayer(req, "agent_call")["capability"].(string)
					caps <- capability
					_ = json.NewEncoder(w).Encode(run.AgentRun{ID: native, Status: "running"})
				case "/runs/" + native + "/events/sse":
					select {
					case ref := <-refs:
						var report any = obj{"transfer_method": "tool_file", "reference": ref}
						if scenario == "legacy-array" {
							id, _ := run.MaterialID(ref)
							report = []obj{{"id": id}}
						}
						agentEvent(w, native, "1", "run_succeeded", "", obj{"session_snapshot": obj{"schema_version": 2, "layers": obj{}}, "output": obj{"report": report}})
					case <-ctx.Done():
						w.WriteHeader(408)
					}
				default:
					t.Error(r.URL)
					w.WriteHeader(404)
				}
			})
			p := run.Principal{Tenant: h.c.Tenant, App: h.req.App, User: h.c.Account, Role: "account"}
			var turn domain.Turn
			if resume {
				graph := strings.NewReplacer(`{"id":"a","data":{"title":"Answer","type":"answer","answer":"前：{{#sys.query#}}。"}}`, `{"id":"native","data":{"type":"agent-v2","version":"2","agent_node_kind":"dify_agent"}}`, `"a"`, `"native"`, "后：{{#r.__action_value#}}。", "文件 {{#native.report.name#}}").Replace(approval)
				h.exec(`UPDATE workflows SET graph=$2 WHERE id=$1`, h.version, graph)
				h.exec(`UPDATE workflow_agent_node_bindings SET workflow_id=$1,workflow_version='original'`, h.version)
				h.req.Inputs = obj{}
				var err error
				turn, err = h.s.Chatflow(ctx, h.req)
				if err != nil {
					t.Fatal(err)
				}
			}
			done := make(chan string, 1)
			go func() {
				if resume {
					ok, err := h.s.Workflows.Worker().RunOnce(ctx, turn.Run)
					if err != nil {
						done <- err.Error()
					} else if !ok {
						done <- "no claim"
					} else {
						r, err := h.s.Workflows.Runs.Get(ctx, turn.Principal, turn.Run)
						if err != nil {
							done <- err.Error()
						} else {
							done <- r.Status + r.Error
						}
					}
					return
				}
				raw, err := h.s.Workflows.SingleNode(ctx, workflow.Request{Target: run.Target{Principal: p, Draft: true}, Origin: "debugger", Inputs: obj{}}, "native")
				if err != nil {
					done <- err.Error()
					return
				}
				done <- string(raw)
			}()
			var token string
			select {
			case token = <-caps:
			case msg := <-done:
				t.Fatal(msg)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			wf := h.s.Workflows
			parent, err := wf.OpenCalls(ctx, token, native)
			if err != nil {
				t.Fatal(err)
			}
			c := parentClient{host: h, owner: parent, native: native, capability: token}
			var ref string
			if foreign {
				ref, _ = c.stageTool(uuid.NewString())
			} else {
				uri := c.uploadTicket(obj{"run_id": native, "capability": token}, "", "报告.txt", "text/plain", 6)
				ref = h.sendFile(uri, "报告.txt", "text/plain", "原文", 201)["reference"].(string)
			}
			refs <- ref
			result := <-done
			if resume {
				if result != "paused" {
					t.Fatal(result)
				}
				h.checkPublishedFile(turn, ref)
				h.approve(turn)
				row := h.run(turn)
				if row.Status != "succeeded" {
					t.Fatal(row.Status, row.Error)
				}
				h.verifyMessage(turn, "normal", "文件 报告.txt")
				return
			}
			if foreign {
				if !strings.Contains(result, "file reference is not accessible") || strings.Contains(result, ref) || h.count("workflow_node_executions WHERE status='failed'") != 1 {
					t.Fatal(result)
				}
				return
			}
			var outcome obj

			if json.Unmarshal([]byte(result), &outcome) != nil || !strings.Contains(result, "/files/agent-call/download?ticket=") || outcome["status"] != "succeeded" || !strings.Contains(result, ref) || !strings.Contains(result, "报告.txt") {
				t.Fatal(outcome["status"], outcome["outputs"])
			}
			report := outcome["outputs"].(obj)["report"]
			if scenario == "legacy-array" {
				report = report.([]any)[0]
			}
			h.readTicket(report.(obj)["url"].(string), "原文")
			if h.count("workflow_node_executions WHERE outputs LIKE '%ticket=%'") != 0 {
				t.Fatal("temporary download persisted")
			}
		})
	}
}

func (h *host) checkPublishedFile(turn domain.Turn, ref string) {
	t := h.t
	ctx := t.Context()
	wf := h.s.Workflows
	events, err := wf.Events(ctx, turn.Principal, turn.Run, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Kind != "node_finished" || !strings.Contains(string(ev.Body), ref) {
			continue
		}
		var raw obj
		if err = json.Unmarshal(ev.Body, &raw); err != nil {
			t.Fatal(err)
		}
		report := raw["data"].(obj)["outputs"].(obj)["report"].(obj)
		link, _ := report["url"].(string)
		if link == "" {
			t.Fatal(report)
		}
		h.readTicket(link, "原文")
		found = true
	}
	if !found {
		t.Fatal("missing published file")
	}
	id, _ := run.MaterialID(ref)
	if rows, err := wf.Runs.OutputPublications(ctx, turn.Principal, uuid.NewString(), "", []string{id}); err != nil || len(rows) != 0 {
		t.Fatal("publication leaked to another run")
	}
	other := turn.Principal
	other.User = uuid.NewString()
	if rows, err := wf.Runs.OutputPublications(ctx, other, turn.Run, "", []string{id}); err != nil || len(rows) != 0 {
		t.Fatal("publication leaked to another user")
	}
	raw, err := wf.Runs.Events(ctx, turn.Principal, turn.Run, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range raw {
		if strings.Contains(string(ev.Body), "ticket=") {
			t.Fatal("ticket persisted in event log")
		}
	}
}
