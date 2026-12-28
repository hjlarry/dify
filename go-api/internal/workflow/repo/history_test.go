package repo_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func dispatch(t *testing.T, s repo.Runs, e domain.Execution) domain.Job {
	t.Helper()
	ctx := t.Context()
	if err := s.Schedule(ctx, e, 0); err != nil {
		t.Fatal(err)
	}
	j, ok, err := s.Claim(ctx, e.Owner.Run, time.Minute)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	return j
}
func sample(kind string) domain.StreamEvent {
	return domain.StreamEvent{Kind: kind, Body: json.RawMessage(`{"event":"` + kind + `"}`)}
}
func endOf(j domain.Job, status string) domain.Completion {
	now := time.Now()
	return domain.Completion{Run: domain.Run{Owner: j.Owner, Task: j.Task, Status: status, Outputs: json.RawMessage(`{"answer":"hello"}`), Tokens: 53, Steps: 1, Elapsed: .25, Finished: &now},
		Events: []domain.StreamEvent{sample("workflow_finished")}}
}
func TestWorkflowHistoryAndTerminalFence(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	ctx := t.Context()
	e := execution(t, s)
	j := dispatch(t, s, e)
	o := j.Owner
	record := func(c domain.Change) {
		t.Helper()
		if err := s.Record(ctx, j, c); err != nil {
			t.Fatal(err)
		}
	}
	record(domain.Change{Initial: true, Events: []domain.StreamEvent{sample("workflow_started")}})
	id := uuid.NewString()
	node := domain.NodeRecord{App: o.App, Workflow: o.Workflow, Node: "call", ID: id, Execution: id, Title: "Tool", Type: "tool", Index: 1, Created: time.Now().Add(-time.Second)}
	if err := s.Record(ctx, j, domain.Change{Initial: true, Start: &node, Events: []domain.StreamEvent{sample("node_started"), {Kind: "invalid", Body: []byte("{")}}}); !errors.Is(err, domain.ErrRunConflict) {
		t.Fatal(err)
	}
	record(domain.Change{Initial: true, Start: &node, Effect: true, Events: []domain.StreamEvent{sample("node_started")}})
	record(domain.Change{Events: []domain.StreamEvent{sample("text_chunk")}})
	node.Outputs, node.Finished, node.Status = json.RawMessage(`{"value":22}`), time.Now(), "succeeded"
	record(domain.Change{Finish: &node, Progress: []byte("checkpoint"), Events: []domain.StreamEvent{sample("node_finished")}})
	pgtest.Exec(t, s.Pool, "UPDATE go_workflow_jobs SET available_at=now()-interval '1 minute' WHERE run_id=$1", o.Run)
	newJob, ok, err := s.Claim(ctx, o.Run, time.Minute)
	if !ok || err != nil || string(newJob.Checkpoint) != "checkpoint" || newJob.Uncertain {
		t.Fatal(newJob, err)
	}
	if err = s.Finish(ctx, j, endOf(j, "failed")); !errors.Is(err, domain.ErrLease) {
		t.Fatal(err)
	}
	end := endOf(newJob, "succeeded")
	if err = s.Finish(ctx, newJob, end); err != nil {
		t.Fatal(err)
	}
	if err = s.Finish(ctx, newJob, end); !errors.Is(err, domain.ErrLease) {
		t.Fatal(err)
	}
	r, err := s.Get(ctx, o.Principal(), o.Run)
	if err != nil || !r.Terminal() || r.Status != "succeeded" || r.Tokens != 53 || r.Steps != 1 || r.Elapsed != .25 || r.Finished == nil || string(r.Outputs) != string(end.Run.Outputs) {
		t.Fatal(r, err)
	}
	var status, outputs string
	var elapsed float64
	var logs int
	if err = s.Pool.QueryRow(ctx, `SELECT status,elapsed_time,outputs,(SELECT count(*) FROM workflow_app_logs WHERE workflow_run_id=$1) FROM workflow_node_executions WHERE workflow_run_id=$1`, o.Run).Scan(&status, &elapsed, &outputs, &logs); err != nil || elapsed < .95 || logs != 1 || status != "succeeded" || outputs != string(node.Outputs) {
		t.Fatal(status, elapsed, outputs, logs, err)
	}
	got, err := s.Events(ctx, o.Principal(), o.Run, 1, 4)
	if err != nil || len(got) != 4 || got[0].Kind != "node_started" || got[1].Kind != "text_chunk" || got[3].Sequence != 5 || got[3].Kind != "workflow_finished" {
		t.Fatal(got, err)
	}
	foreign := o.Principal()
	foreign.App = uuid.NewString()
	if got, err = s.Events(ctx, foreign, o.Run, 0, 1); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}

func TestStopRacesRunCompletion(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	ctx := t.Context()
	base := execution(t, s)
	for range 12 {
		base.Task, base.Owner.Run = uuid.NewString(), uuid.NewString()
		j := dispatch(t, s, base)
		o := j.Owner
		stop := make(chan error, 1)
		go func() { stop <- s.Stop(ctx, o.Principal(), j.Task) }()
		err := s.Finish(ctx, j, endOf(j, "succeeded"))
		if e := <-stop; e != nil {
			t.Fatal(e)
		}
		status := "succeeded"
		if errors.Is(err, domain.ErrStopped) {
			status = "stopped"
			err = s.Finish(ctx, j, endOf(j, status))
		}
		if err != nil {
			t.Fatal(err)
		}
		r, err := s.Get(ctx, o.Principal(), o.Run)
		if err != nil || r.Status != status || r.Stopping != (status == "stopped") {
			t.Fatal(r, err)
		}
		events, err := s.Events(ctx, o.Principal(), o.Run, 0, 10)
		if err != nil || len(events) != 1 {
			t.Fatal(events, err)
		}
	}
}

func TestWorkflowConversationIsolation(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	ctx := t.Context()
	e := execution(t, s)
	o := &e.Owner
	o.Mode, o.Conversation = "advanced-chat", uuid.NewString()
	pgtest.Exec(t, s.Pool, "UPDATE apps SET mode='advanced-chat' WHERE id=$1", o.App)
	pgtest.Exec(t, s.Pool, "UPDATE workflows SET type='chat',conversation_variables='{}' WHERE id=$1", o.Workflow)
	pgtest.Exec(t, s.Pool, `INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,from_end_user_id)
 VALUES($1,$2,'advanced-chat','chat','{}','normal','api',$3)`, o.Conversation, o.App, o.User)
	e.Definition.Mode, e.Definition.Type = o.Mode, "chat"
	other := e
	other.Owner.Conversation = uuid.NewString()
	if err := s.Schedule(ctx, other, 0); !errors.Is(err, domain.ErrNoWorkflow) {
		t.Fatal(err)
	}
	j := dispatch(t, s, e)
	variable := uuid.NewString()
	write := func(value string) error {
		return s.Record(ctx, j, domain.Change{Variables: []domain.Variable{{ID: variable, Data: json.RawMessage(value)}}})
	}
	if err := write(`{"value":"one"}`); err != nil {
		t.Fatal(err)
	}
	if err := write(`{"value":"two"}`); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, "UPDATE conversations SET is_deleted=true WHERE id=$1", o.Conversation)
	if err := write(`{"value":"three"}`); !errors.Is(err, domain.ErrRunConflict) {
		t.Fatal(err)
	}
	var data string
	if err := s.Pool.QueryRow(ctx, "SELECT data FROM workflow_conversation_variables WHERE app_id=$1 AND conversation_id=$2 AND id=$3", o.App, o.Conversation, variable).Scan(&data); err != nil || data != `{"value":"two"}` {
		t.Fatal(data, err)
	}
}
