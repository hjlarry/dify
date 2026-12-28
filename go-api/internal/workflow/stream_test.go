package workflow_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func TestWorkflowSubscriptionCursor(t *testing.T) {
	c, s := executionHost(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req := runRequest(t, c, approvalGraph)
	req.Inputs = engine.Fields{"text": "approval"}
	e, err := s.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	row := executeJob(t, s, e)
	if row.Status != "paused" {
		t.Fatal(row.Status, row.Error)
	}
	o := e.Owner
	sub := usecase.Subscription{Reader: s.Runs, Principal: o.Principal(), ID: o.Run, Origin: "service-api"}
	bad := sub
	bad.Principal.User = uuid.NewString()
	if _, _, err = bad.Snapshot(ctx, true); !errors.Is(err, domain.ErrNoRun) {
		t.Fatal(err)
	}
	if r, err := s.Runs.AppRun(ctx, o.Tenant, o.App, o.Run); err != nil || r.Owner != o {
		t.Fatal(err)
	}
	if _, err = s.Runs.AppRun(ctx, uuid.NewString(), o.App, o.Run); !errors.Is(err, domain.ErrNoRun) {
		t.Fatal(err)
	}
	state, initial, err := sub.Snapshot(ctx, true)
	if err != nil || len(state.Forms) != 1 || state.Cursor == 0 || initial[0].Kind != "ping" || initial[1].Kind != "workflow_started" || initial[len(initial)-1].Kind != "workflow_paused" {
		t.Fatal(len(initial), len(state.Forms), err)
	}
	for _, frame := range initial {
		if frame.Kind == "node_finished" && (!bytes.Contains(frame.Body, []byte(`"outputs":null`)) || !bytes.Contains(frame.Body, []byte(`"inputs":null`))) {
			t.Fatal("snapshot contains private node details")
		}
	}
	if err = sub.Follow(ctx, state.Cursor, initial, func(domain.StreamEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
	blocking, err := usecase.Blocking(row, initial[len(initial)-1])
	if err != nil || blocking["data"].(engine.Fields)["status"] != "paused" {
		t.Fatal(err)
	}
	token, _ := state.Forms[0].Record.Disposition(false)
	internal, _ := state.Forms[0].Record.Disposition(true)
	if !bytes.Contains(initial[len(initial)-1].Body, []byte(token)) || bytes.Contains(initial[len(initial)-1].Body, []byte(internal)) {
		t.Fatal("wrong recipient")
	}
	thin, now, err := sub.Snapshot(ctx, false)
	if err != nil || thin.Cursor != state.Cursor || len(now) != 1 || now[0].Kind != "ping" {
		t.Fatal(err)
	}
	// Engine finishes between reading the pause and sending its first byte.
	if err = s.SubmitForm(ctx, o.Principal(), sub.Origin, token, "ok", engine.Fields{"note": "yes"}); err != nil {
		t.Fatal(err)
	}
	if run := executeJob(t, s, e); run.Status != "succeeded" {
		t.Fatal(run.Status, run.Error)
	}
	sub.ContinueOnPause = true
	counts := map[string]int{}
	last := state.Cursor
	err = sub.Follow(ctx, state.Cursor, initial, func(ev domain.StreamEvent) error {
		if ev.Sequence != 0 {
			if ev.Sequence != last+1 {
				t.Fatalf("expected %d, got %d", last+1, ev.Sequence)
			}
			last = ev.Sequence
		}
		counts[ev.Kind]++
		return nil
	})
	if err != nil || counts["workflow_paused"] != 1 || counts["workflow_started"] != 2 || counts["workflow_finished"] != 1 || counts["human_input_form_filled"] != 1 {
		t.Fatal(counts, err)
	}
	_, terminal, err := sub.Snapshot(ctx, true)
	if err != nil || len(terminal) != 1 || terminal[0].Kind != "workflow_finished" {
		t.Fatal(len(terminal), err)
	}
	var b engine.Fields
	if json.Unmarshal(terminal[0].Body, &b) != nil || b["task_id"] != o.Run {
		t.Fatal(b)
	}
	done := errors.New("disconnected")
	if err = sub.Follow(ctx, 0, nil, func(domain.StreamEvent) error { return done }); !errors.Is(err, done) {
		t.Fatal(err)
	}
}

type quietReader struct{ usecase.EventReader }

func (quietReader) Events(ctx context.Context, p domain.Principal, id string, after int64, n int) ([]domain.StreamEvent, error) {
	return nil, nil
}
func TestWorkflowEventHeartbeat(t *testing.T) {
	sub := usecase.Subscription{Reader: quietReader{}, Heartbeat: 5 * time.Millisecond, Idle: time.Second}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var beats int
	err := sub.Follow(ctx, 0, nil, func(ev domain.StreamEvent) error {
		if ev.Kind != "ping" {
			t.Fatal(ev.Kind)
		}
		beats++
		if beats == 2 {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || beats != 2 {
		t.Fatal(beats, err)
	}
}
