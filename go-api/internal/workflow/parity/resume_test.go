package parity

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func pythonPause(t *testing.T, entry *pause) (domain.RunOwner, domain.Pause) {
	t.Helper()
	o := domain.RunOwner{Tenant: "test_tenant", App: "test_app", Workflow: "test_workflow", Run: "run", User: "test_user", Role: "account", Mode: "workflow"}
	var row domain.Pause
	b, err := json.Marshal(entry.Row)
	if err != nil || json.Unmarshal(b, &row) != nil || !row.Valid(o) {
		t.Fatal("invalid reference row")
	}
	return o, row
}

func TestPythonCheckpointResume(t *testing.T) {
	corpus := corpusFor(t)
	for _, name := range []string{"resume", "timeout", "parallel_forms", "legacy_resume"} {
		t.Run(name, func(t *testing.T) {
			scene := corpus[name]
			p, _ := prepare(t, scene)
			ids := identities{}
			for i, previous := range scene.Expected.Phases {
				if previous.Pause == nil {
					continue
				}
				o, row := pythonPause(t, previous.Pause)
				data, err := usecase.DecodePause(o, row, p, []byte(previous.Pause.Object))
				if err != nil {
					t.Fatal(i, err)
				}
				// No Start or Tool executor is registered in the new process.
				var raw, visible []record
				reg := engine.Registry{
					{Type: "answer", Version: "1"}: nodes.Answer,
					{Type: "human-input", Version: "1"}: nodes.HumanInput(func(_ context.Context, in engine.Invocation) (nodes.Form, error) {
						state := "submitted"
						if in.Node.ID == "audit" && i == 0 {
							state = "waiting"
						} else if name == "timeout" {
							state = "timeout"
						}
						return nodes.Form{NodeID: in.Node.ID, ID: in.SessionID, Action: "approve", Content: "Proceed?", Status: state}, nil
					}),
				}
				e := engine.Engine{Registry: reg, Parallelism: 1, RunID: o.Run, Visible: func(_ context.Context, e engine.Event) error { visible = append(visible, capture(e)); return nil }}
				out, err := e.Resume(t.Context(), p, data.Checkpoint, func(_ context.Context, e engine.Event) error {
					raw = append(raw, capture(e))
					if form, ok := nodes.FormCompletion(e); ok {
						visible = append(visible, capture(form))
					}
					return nil
				})
				if err != nil {
					t.Fatal(i, err)
				}
				want := scene.Expected.Phases[i+1]
				if out.Elapsed < 1250*time.Millisecond || out.Steps != want.Steps || out.Usage.Total != int64(want.Tokens) {
					t.Fatal(i, out.Steps, out.Usage, out.Elapsed)
				}
				// UUIDs in the imported corpus are already normalized across phases.
				// Seed the identity map with every UUID from the original pause event.
				_ = ids.records(t, previous.Raw)
				if err := compareGroups("raw", want.Raw, ids.records(t, raw)); err != nil {
					t.Fatal(i, err)
				}
				chunks := want.Visible
				if name == "legacy_resume" {
					// The old Python filter restarts at byte zero. Never duplicate the
					// prefix that was already visible to a subscriber before suspension.
					before := previous.Visible
					if len(chunks) < len(before) || compareRecords("legacy-prefix", before, chunks[:len(before)]) != nil {
						t.Fatal("unexpected legacy prefix")
					}
					chunks = chunks[len(before):]
				}
				if err := compareRecords("visible", chunks, ids.records(t, visible)); err != nil {
					t.Fatal(i, err)
				}
				if want.Pause != nil {
					_, nextRow := pythonPause(t, want.Pause)
					data.Checkpoint = out.Checkpoint
					stored, err := usecase.EncodePause(o, nextRow, p, data)
					if err != nil {
						t.Fatal(err)
					}
					next, err := usecase.DecodePause(o, nextRow, p, stored)
					if err != nil || !slices.Equal(next.Checkpoint, data.Checkpoint) {
						t.Fatal("new pause was not preserved", err)
					}
				}
			}
		})
	}
}

func TestPythonCheckpointOwnership(t *testing.T) {
	scene := corpusFor(t)["resume"]
	p, _ := prepare(t, scene)
	item := scene.Expected.Phases[0].Pause
	o, row := pythonPause(t, item)
	data := item.Object
	for _, bad := range []string{data[:len(data)/2], strings.ReplaceAll(data, "test_tenant", "another"), strings.ReplaceAll(data, "test_user", "other"), strings.ReplaceAll(data, "3.0", "8.0"), strings.ReplaceAll(data, "4.0", "8.0"), strings.ReplaceAll(data, "hitl_required", "unknown"), strings.ReplaceAll(data, "test_app", "wrong_app")} {
		if _, err := usecase.DecodePause(o, row, p, []byte(bad)); !errors.Is(err, domain.ErrPause) {
			t.Fatal("accepted corrupt or foreign state")
		}
	}
	now := time.Now()
	row.Resumed = &now
	if _, err := usecase.DecodePause(o, row, p, []byte(data)); !errors.Is(err, domain.ErrPause) {
		t.Fatal("resumed twice")
	}
}
func TestGoHumanInputPhases(t *testing.T) {
	corpus := corpusFor(t)
	for _, name := range []string{"parallel_forms", "timeout", "resume"} {
		t.Run(name, func(t *testing.T) {
			scene := corpus[name]
			ids := identities{}
			var state []byte
			var calls []record
			o, _ := pythonPause(t, scene.Expected.Phases[0].Pause)
			for phase, want := range scene.Expected.Phases {
				p, _ := prepare(t, scene)
				var raw, visible []record
				e := engine.Engine{RunID: o.Run, Parallelism: 1, Visible: func(_ context.Context, e engine.Event) error { visible = append(visible, capture(e)); return nil }, Registry: engine.Registry{
					{Type: "start", Version: "1"}:  nodes.Start,
					{Type: "answer", Version: "1"}: nodes.Answer,
					{Type: "tool", Version: "1"}: func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
						var fields engine.Fields
						if err := json.Unmarshal(scene.Case.Responses[in.Node.ID], &fields); err != nil {
							return engine.Result{}, err
						}
						calls = append(calls, record{"node": in.Node.ID, "outputs": fields})
						return engine.Result{Inputs: engine.Fields{"mock": "inputs"}, Outputs: fields, Order: []string{"text", "files", "json"}}, nil
					},
					{Type: "human-input", Version: "1"}: nodes.HumanInput(func(_ context.Context, in engine.Invocation) (nodes.Form, error) {
						status := "waiting"
						if phase > 0 && (in.Node.ID == "review" || phase > 1) {
							status = "submitted"
							if name == "timeout" {
								status = "timeout"
							}
						}
						return nodes.Form{ID: in.ID, NodeID: in.Node.ID, Content: "Proceed?", Status: status, Action: "approve"}, nil
					}),
				}}
				sink := func(_ context.Context, e engine.Event) error {
					raw = append(raw, capture(e))
					if form, ok := nodes.FormCompletion(e); ok {
						visible = append(visible, capture(form))
					}
					return nil
				}
				var out engine.Outcome
				var err error
				if phase == 0 {
					var inputs engine.Fields
					if err = json.Unmarshal(scene.Case.Inputs, &inputs); err != nil {
						t.Fatal(err)
					}
					vars, errInit := workflow.NewRunPool(t.Context(), p, workflow.Bootstrap{Tenant: o.Tenant, Inputs: inputs, System: engine.Fields{"user_id": o.User, "app_id": o.App, "workflow_id": o.Workflow, "workflow_run_id": o.Run, "query": inputs["query"]}}, nil)
					if errInit != nil {
						t.Fatal(errInit)
					}
					out, err = e.Run(t.Context(), p, vars, sink)
				} else {
					out, err = e.Resume(t.Context(), p, state, sink)
				}
				if err != nil || out.Steps != want.Steps || out.Usage.Total != int64(want.Tokens) {
					t.Fatal(phase, out.Status, out.Steps, err)
				}
				if err = compareGroups("raw", want.Raw, ids.records(t, raw)); err != nil {
					t.Fatal(phase, err)
				}
				if err = compareRecords("visible", want.Visible, ids.records(t, visible)); err != nil {
					t.Fatal(phase, err)
				}
				if want.Pause != nil {
					_, row := pythonPause(t, want.Pause)
					object, err := usecase.EncodePause(o, row, p, usecase.ResumeData{Checkpoint: out.Checkpoint})
					if err != nil {
						t.Fatal(err)
					}
					actual, err := usecase.DecodePause(o, row, p, object)
					if err != nil {
						t.Fatal(err)
					}
					row.ID = "stale"
					if _, err := usecase.DecodePause(o, row, p, object); !errors.Is(err, domain.ErrPause) {
						t.Fatal("reused unrelated pause")
					}
					state = actual.Checkpoint
				}
			}
			if err := compareGroups("calls", scene.Expected.Calls, ids.records(t, calls)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestPythonPositionalCheckpoint(t *testing.T) {
	scene := corpusFor(t)["legacy_resume"]
	p, _ := prepare(t, scene)
	paused := scene.Expected.Phases[0].Pause
	owner, row := pythonPause(t, paused)
	var wrapper, runtime, execution record
	if json.Unmarshal([]byte(paused.Object), &wrapper) != nil || json.Unmarshal([]byte(wrapper.str("serialized_graph_runtime_state")), &runtime) != nil || json.Unmarshal([]byte(runtime.str("graph_execution")), &execution) != nil {
		t.Fatal("invalid test pause")
	}
	runtime["graph_edge_states"] = record{"edge_0": "taken", "edge_1": "taken", "edge_2": "taken", "edge_3": "unknown"}
	for _, version := range []string{"2.0", "1.0"} {
		runtime["version"] = version
		if version == "1.0" {
			runtime["graph_state"] = record{"nodes": runtime["graph_node_states"], "edges": runtime["graph_edge_states"]}
			runtime["paused_nodes"] = []string{"review"}
			runtime["deferred_nodes"] = []string{}
			runtime["ready_queue"] = `{"version":"1.0","items":[]}`
			for _, key := range []string{"graph_node_states", "graph_edge_states", "container_frames", "container_runs", "deferred_ready_tasks"} {
				delete(runtime, key)
			}
			execution["version"], execution["type"] = version, "GraphExecution"
			for _, x := range execution["node_executions"].([]any) {
				delete(x.(map[string]any), "frame_id")
			}
			b, _ := json.Marshal(execution)
			runtime["graph_execution"] = string(b)
		}
		b, _ := json.Marshal(runtime)
		wrapper["serialized_graph_runtime_state"] = string(b)
		b, _ = json.Marshal(wrapper)
		data, err := usecase.DecodePause(owner, row, p, b)
		if err != nil {
			t.Fatal(version, err)
		}
		var text strings.Builder
		e := engine.Engine{Registry: engine.Registry{
			{Type: "answer", Version: "1"}: nodes.Answer,
			{Type: "human-input", Version: "1"}: nodes.HumanInput(func(_ context.Context, in engine.Invocation) (nodes.Form, error) {
				return nodes.Form{NodeID: in.Node.ID, ID: in.SessionID, Action: "approve", Content: "Proceed?", Status: "submitted"}, nil
			}),
		}, Visible: func(_ context.Context, e engine.Event) error { text.WriteString(e.Chunk.Text); return nil }}
		out, err := e.Resume(t.Context(), p, data.Checkpoint, nil)
		if err != nil || text.String() != "done approve" || out.Outputs["answer"] != "opened tool result. done approve" {
			t.Fatal(err, out, text.String())
		}
	}
}
