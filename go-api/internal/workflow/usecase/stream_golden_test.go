package usecase

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type streamJournal []domain.StreamEvent

func (j *streamJournal) Record(_ context.Context, _ domain.Job, c domain.Change) error {
	*j = append(*j, c.Events...)
	return nil
}

func TestWorkflowStreamConversion(t *testing.T) {
	raw, err := os.ReadFile("../../../golden/streams/workflow.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []engine.Fields
	if err = json.Unmarshal(raw, &want); err != nil || len(want) != 3 {
		t.Fatal(err)
	}
	job := domain.Job{Execution: domain.Execution{Task: "task-1", Owner: domain.RunOwner{Run: "run-1", Workflow: "workflow-1"}, Inputs: json.RawMessage(`{"query":"hello"}`)}}
	var frames streamJournal
	start := time.Unix(1700000000, 0)
	h := NewHistory(&frames, job, domain.Position{Created: start})
	before := time.Now().Unix()
	if err = h.Observe(t.Context(), engine.Event{RunID: job.Owner.Run, Kind: engine.GraphRunStarted, Reason: "initial"}); err != nil {
		t.Fatal(err)
	}
	after := time.Now().Unix()
	if err = h.Visible(t.Context(), engine.Event{RunID: job.Owner.Run, Kind: engine.NodeRunStreamChunk, Chunk: engine.Chunk{Text: "你好\n", Selector: engine.Selector{"llm", "text"}}}); err != nil {
		t.Fatal(err)
	}
	finish := start.Add(time.Second)
	final, err := FinishFrame(domain.Run{Owner: job.Owner, Task: job.Task, Status: "succeeded", Created: start, Finished: &finish, Elapsed: 0.25, Steps: 3, Tokens: 5, Outputs: json.RawMessage(`{"text":"你好\n"}`)}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	frames = append(frames, final)
	if len(frames) != len(want) {
		t.Fatal(len(frames))
	}
	for i, frame := range frames {
		var got engine.Fields
		if err = json.Unmarshal(frame.Body, &got); err != nil {
			t.Fatal(err)
		}
		if frame.Kind == "workflow_started" {
			data := got["data"].(engine.Fields)
			ts := int64(data["created_at"].(float64))
			if ts < before || ts > after {
				t.Fatal(ts)
			}
			data["created_at"] = float64(start.Unix())
		}
		if got["event"] != frame.Kind || !reflect.DeepEqual(got, want[i]) {
			t.Fatalf("frame %d got %#v want %#v", i, got, want[i])
		}
	}
}
