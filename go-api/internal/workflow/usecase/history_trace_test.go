package usecase

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestHistoryFrameIndices(t *testing.T) {
	h := NewHistory(nil, domain.Job{}, domain.Position{})
	frame := func(id, kind, parent string, index int) {
		t.Helper()
		h.active[id] = domain.NodeRecord{Node: id, Type: kind}
		if err := h.Observe(t.Context(), engine.Event{Kind: engine.FrameStarted, ContainerInvocationID: id, FrameID: id, ParentFrameID: parent, Index: index}); err != nil {
			t.Fatal(err)
		}
	}
	finish := func(frame string, meta engine.Fields) engine.Fields {
		t.Helper()
		h.active["child"] = domain.NodeRecord{Node: "run", Type: "agent", Created: time.Now()}
		var change domain.Change
		err := h.finishNode(&change, engine.Event{Kind: engine.NodeRunSucceeded, InvocationID: "child", NodeID: "run", ContainerID: frame, FrameID: frame, Hidden: true, Result: engine.Result{Metadata: meta}})
		if err != nil {
			t.Fatal(err)
		}
		var fields engine.Fields
		if err := json.Unmarshal(change.Finish.Metadata, &fields); err != nil {
			t.Fatal(err)
		}
		return fields
	}
	frame("each", "iteration", "", 0)
	frame("repeat", "loop", "each", 3)
	want := finish("repeat", nil)
	if want["iteration_id"] != "each" || want["iteration_index"] != float64(0) || want["loop_id"] != "repeat" || want["loop_index"] != float64(3) {
		t.Fatal(want)
	}
	preserved := finish("repeat", engine.Fields{"loop_id": "nested", "loop_index": 2})
	if preserved["loop_id"] != "nested" || preserved["loop_index"] != float64(2) {
		t.Fatal(preserved)
	}
	frame("call", "tool", "repeat", -1)
	if got := finish("call", nil); len(got) != 0 {
		t.Fatal("leaked parent frame", got)
	}
}
