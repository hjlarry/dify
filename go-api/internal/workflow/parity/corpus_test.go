// Package parity contains the offline Python reference suite. No reference
// environment is required to run it after the cutover.
package parity

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const manifestDigest = "7eb3a7e6ae8401b0c2029f513152567098e49faba405bfa0b07138cf4eba7283"

type manifest struct {
	Dify, Graphon, Commit string
	Registry              map[string][]string
	Cases                 []struct{ Name, Family, SHA256, Graph, Inputs string }
}

type scenario struct {
	Case struct {
		Name, Family, Control, Version string
		Workflow, Inputs, Child, File  json.RawMessage
		Responses                      map[string]json.RawMessage
		Failures                       int
		Invalid                        bool
	}
	Expected evidence
}

type evidence struct {
	Rejection     map[string]string
	Phases        []phase
	Calls, Hidden []record
}

type phase struct {
	Raw, Visible  []record
	Tokens, Steps int
	Pause         *pause
}

type pause struct {
	Row    map[string]any
	Object string
}

type record map[string]any

func (r record) str(key string) string {
	value, _ := r[key].(string)
	return value
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func loadCorpus(root fs.FS) (map[string]scenario, error) {
	data, err := fs.ReadFile(root, "manifest.json")
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m.Dify != "1.21.1" || m.Graphon != "0.10.0" || m.Commit != "59bbccaa06b23ffe56217a00dce158bc640de818" || digest(data) != manifestDigest {
		return nil, fmt.Errorf("unexpected Graphon reference manifest or provenance")
	}
	corpus := make(map[string]scenario, len(m.Cases))
	covered := map[string]bool{}
	for _, item := range m.Cases {
		raw, err := fs.ReadFile(root, item.Name+".json")
		if err != nil {
			return nil, err
		}
		var scene scenario
		if err := json.Unmarshal(raw, &scene); err != nil {
			return nil, fmt.Errorf("%s: %w", item.Name, err)
		}
		if _, dup := corpus[item.Name]; dup || scene.Case.Name != item.Name || scene.Case.Family != item.Family || digest(raw) != item.SHA256 || digest(scene.Case.Workflow) != item.Graph || digest(scene.Case.Inputs) != item.Inputs {
			return nil, fmt.Errorf("%s: duplicate or changed recording", item.Name)
		}
		if err := validateRecording(scene); err != nil {
			return nil, fmt.Errorf("%s: %w", item.Name, err)
		}
		if !scene.Case.Invalid {
			for _, workflow := range []json.RawMessage{scene.Case.Workflow, scene.Case.Child} {
				if workflow == nil {
					continue
				}
				var w struct {
					Graph struct {
						Nodes []struct {
							Data struct{ Type, Version string }
						}
					}
				}
				if err := json.Unmarshal(workflow, &w); err != nil {
					return nil, err
				}
				for _, n := range w.Graph.Nodes {
					kind, v := n.Data.Type, n.Data.Version
					if v == "" {
						v = "1"
					}
					if kind == "variable-assigner" {
						kind = "variable-aggregator"
					}
					if !slices.Contains(m.Registry[kind], v) {
						return nil, fmt.Errorf("%s: unregistered node %s@%s", item.Name, kind, v)
					}
					covered[kind+"@"+v] = true
				}
			}
		}
		corpus[item.Name] = scene
	}
	for kind, versions := range m.Registry {
		for _, v := range versions {
			if !covered[kind+"@"+v] {
				return nil, fmt.Errorf("missing coverage for %s@%s", kind, v)
			}
		}
	}
	return corpus, nil
}

func validateRecording(s scenario) error {
	e := s.Expected
	if s.Case.Invalid {
		if len(e.Phases) != 0 || e.Rejection["stage"] != "graph_init" || e.Rejection["type"] == "" || e.Rejection["message"] == "" {
			return fmt.Errorf("missing graph rejection")
		}
		return nil
	}
	if len(e.Phases) == 0 || e.Rejection != nil {
		return fmt.Errorf("missing run")
	}
	for i, p := range e.Phases {
		if err := validateOrder(p.Raw); err != nil {
			return fmt.Errorf("phase %d: %w", i, err)
		}
		terminal := p.Raw[len(p.Raw)-1].str("kind")
		paused := terminal == "GraphRunPaused"
		if paused != (p.Pause != nil) || paused != (i < len(e.Phases)-1) {
			return fmt.Errorf("incomplete pause lifecycle")
		}
		if paused {
			if err := checkPause(p.Pause, s.Case.Name == "legacy_resume"); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkPause(saved *pause, legacy bool) error {
	var envelope struct {
		Version string
		Entity  struct {
			Entity struct {
				Run string `json:"workflow_execution_id"`
				App struct {
					Workflow string `json:"workflow_id"`
				} `json:"app_config"`
			}
		} `json:"generate_entity"`
		Runtime string `json:"serialized_graph_runtime_state"`
		Filter  string `json:"serialized_response_stream_filter_state"`
	}
	if err := json.Unmarshal([]byte(saved.Object), &envelope); err != nil {
		return err
	}
	entity := envelope.Entity.Entity
	if envelope.Version != "1" || saved.Row["workflow_run_id"] != entity.Run || saved.Row["workflow_id"] != entity.App.Workflow || saved.Row["resumed_at"] != nil || saved.Row["state_object_key"] == nil {
		return fmt.Errorf("pause does not belong to run and version")
	}
	var runtime struct {
		Version   string
		Execution string          `json:"graph_execution"`
		Pending   string          `json:"deferred_ready_tasks"`
		Variables json.RawMessage `json:"variable_pool"`
	}
	if err := json.Unmarshal([]byte(envelope.Runtime), &runtime); err != nil {
		return err
	}
	var graph struct{ Paused bool }
	var queue struct{ Items []json.RawMessage }
	if runtime.Version != "3.0" || len(runtime.Variables) == 0 || json.Unmarshal([]byte(runtime.Execution), &graph) != nil || !graph.Paused || json.Unmarshal([]byte(runtime.Pending), &queue) != nil || len(queue.Items) == 0 {
		return fmt.Errorf("invalid paused runtime")
	}
	if legacy && envelope.Filter == "" {
		return nil
	}
	var stream struct{ Version string }
	if json.Unmarshal([]byte(envelope.Filter), &stream) != nil || stream.Version != "4.0" {
		return fmt.Errorf("invalid response filter")
	}
	return nil
}

func corpusFor(t *testing.T) map[string]scenario {
	t.Helper()
	corpus, err := loadCorpus(os.DirFS("testdata/graphon"))
	if err != nil {
		t.Fatal(err)
	}
	return corpus
}

func TestGraphonReferenceCorpus(t *testing.T) {
	corpus := corpusFor(t)
	// Assert observable outcomes independently of the file hashes.
	for name, want := range map[string]string{
		"retry_then_ok": "GraphRunPartialSucceeded", "retry_exhausted": "GraphRunFailed",
		"default_value": "GraphRunPartialSucceeded", "fail_branch": "GraphRunPartialSucceeded",
		"iteration_terminated": "GraphRunFailed", "depth_limit": "GraphRunFailed",
		"stop_active": "GraphRunAborted", "stop_retry": "GraphRunAborted", "step_limit": "GraphRunAborted", "time_limit": "GraphRunAborted",
	} {
		raw := corpus[name].Expected.Phases[0].Raw
		if got := raw[len(raw)-1].str("kind"); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
	for name, want := range map[string]string{
		"issue_170":         "# Du Fu\n\nSpring View\n\n# Li Bai\n\nQuiet Night Thought",
		"parallel_reverse":  "Quiet Night Thought / Spring View",
		"repeated_selector": "Quiet Night Thought + Quiet Night Thought",
		"skipped_answer":    "only", "loop_answer": "1\n2\nhello Go + 2",
		"resume": "opened tool result. done approve", "timeout": "opened tool result. done ",
		"parallel_forms": "opened tool result. done approve",
	} {
		var chunks strings.Builder
		for _, p := range corpus[name].Expected.Phases {
			for _, e := range p.Visible {
				chunks.WriteString(e.str("chunk"))
			}
		}
		if chunks.String() != want {
			t.Errorf("%s: got %q", name, chunks.String())
		}
	}
	for name, want := range map[string]string{
		"iteration_nested": "[[1,10],[2,20],[3,30]]", "iteration_flat": "[1,10,2,20,3,30]",
		"iteration_continue_on_error": "[[1,10],null,[3,30]]", "iteration_remove_abnormal_output": "[[1,10],[3,30]]",
	} {
		raw := corpus[name].Expected.Phases[0].Raw
		output := raw[len(raw)-1]["outputs"].(map[string]any)["output"]
		got, err := json.Marshal(output)
		if err != nil || string(got) != want {
			t.Errorf("%s: got %s (%v)", name, got, err)
		}
	}
	child := corpus["nested_workflow"].Expected
	rounds := 0
	for _, e := range child.Hidden {
		if e.str("kind") == "NodeRunSucceeded" && e.str("node_id") == "inner" {
			rounds++
			round := e["outputs"].(map[string]any)["loop_round"]
			if !reflect.DeepEqual(round, map[string]any{"value": float64(1), "value_type": "integer"}) {
				t.Errorf("child did not break")
			}
		}
	}
	if rounds != 3 {
		t.Errorf("expected one child per parent round, got %d", rounds)
	}
	if p := corpus["parallel_forms"].Expected; len(p.Phases) != 3 || len(p.Calls) != 1 {
		t.Fatal("missing second pause or duplicated tool call")
	}
	if !reflect.DeepEqual(corpus["isolated_alpha"].Case.Workflow, corpus["isolated_beta"].Case.Workflow) {
		t.Fatal("concurrent runs used different graphs")
	}
}
