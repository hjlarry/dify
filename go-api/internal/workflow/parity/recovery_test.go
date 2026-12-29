package parity

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

func TestGraphonFailureRecovery(t *testing.T) {
	t.Run("lease_lost_after_tool", recoverTool)
	t.Run("stop_during_resume", stopDuringResume)
}

type chargeRecorder struct {
	commercial.CommunityPorts
	reserves, reports, releases atomic.Int32
}

func (c *chargeRecorder) Reserve(_ context.Context, q commercial.QuotaRequest) (commercial.QuotaCheckResult, error) {
	if q.RequestID == "" || q.Amount != 1 || q.Resource != commercial.Workflow {
		return commercial.QuotaCheckResult{}, commercial.ErrInvalidQuota
	}
	c.reserves.Add(1)
	return commercial.QuotaCheckResult{Allowed: true, ReservationID: "charge-" + q.RequestID}, nil
}
func (c *chargeRecorder) ReportUsage(_ context.Context, r commercial.UsageReport) error {
	if r.ReservationID != "charge-"+r.RunID || r.ActualAmount != 1 {
		return commercial.ErrInvalidQuota
	}
	c.reports.Add(1)
	return nil
}
func (c *chargeRecorder) Release(context.Context, commercial.UsageReport) error {
	c.releases.Add(1)
	return nil
}

type lostWriter struct{ usecase.JobStore }

func (lostWriter) Finish(context.Context, domain.Job, domain.Completion) error {
	return context.Canceled
}

func recoverTool(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	c, s := recoveryHost(t)
	bill := &chargeRecorder{}
	s.Admission.Cloud, s.Admission.SaaS = true, bill
	const graph = `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"t","data":{"type":"tool","title":"Action"}},{"id":"end","data":{"type":"end","outputs":[{"variable":"reply","value_selector":["t","text"]}]}}],"edges":[{"source":"s","target":"t"},{"source":"t","target":"end"}]}`
	e, err := s.Submit(ctx, workflowtest.Request(t, c, graph))
	if err != nil {
		t.Fatal(err)
	}
	o := e.Owner
	var effects atomic.Int32
	const parts = 72
	want := strings.Repeat("阅", parts)
	fresh := func() usecase.Worker {
		w := s.Worker()
		w.Prepare = func(ctx context.Context, j domain.Job) (usecase.Program, error) {
			prog, err := s.Prepare(ctx, j)
			if err != nil {
				return prog, err
			}
			prog.Engine.Registry[engine.Key{Type: "tool", Version: "1"}] = func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
				effects.Add(1)
				for i := range parts {
					if err := emit(engine.Chunk{Selector: engine.Selector{in.Node.ID, "text"}, Text: "阅", Final: i == parts-1}); err != nil {
						return engine.Result{}, err
					}
				}
				return engine.Result{Outputs: engine.Fields{"text": want}, Usage: engine.Usage{Total: 11}}, ctx.Err()
			}
			return prog, nil
		}
		return w
	}
	first := fresh()
	first.Store = lostWriter{first.Store}
	if ok, err := first.RunOnce(ctx, o.Run); !ok || !errors.Is(err, context.Canceled) || effects.Load() != 1 {
		t.Fatalf("interruption: %v %v effects=%d", ok, err, effects.Load())
	}
	if ok, err := fresh().RunOnce(ctx, o.Run); ok || err != nil {
		t.Fatal("live lease was stolen", ok, err)
	}

	sub := usecase.Subscription{Reader: s, Principal: o.Principal(), ID: o.Run, Origin: e.Origin, Idle: 3 * time.Second}
	var replay []domain.StreamEvent
	err = sub.Follow(ctx, 0, nil, func(ev domain.StreamEvent) error {
		replay = append(replay, ev)
		if ev.Kind == "text_chunk" {
			return io.ErrClosedPipe
		}
		return nil
	})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("no early text before worker exit", err)
	}
	after := replay[len(replay)-1].Sequence
	blocked, release := make(chan struct{}), make(chan struct{})
	client := make(chan error, 1)
	go func() {
		client <- sub.Follow(ctx, after, nil, func(ev domain.StreamEvent) error {
			if ev.Sequence == after+1 {
				close(blocked)
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			replay = append(replay, ev)
			return nil
		})
	}()
	select {
	case <-blocked:
	case err := <-client:
		t.Fatal("client did not resume", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	// Freeze an actual subscriber while a different worker recovers the
	// committed prefix. Eight duplicate deliveries compete for the same lease.
	pgtest.Exec(t, c.Storage.PG, "UPDATE go_workflow_jobs SET available_at=now()-interval '1 second' WHERE run_id=$1", o.Run)
	redeliver(t, ctx, fresh(), o.Run)
	row, err := s.Runs.Get(ctx, o.Principal(), o.Run)
	if err != nil || row.Status != "succeeded" || row.Steps != 3 || row.Tokens != 11 || string(row.Outputs) != `{"reply":"`+want+`"}` {
		t.Fatal(row.Status, row.Error, row.Steps, row.Tokens, string(row.Outputs), err)
	}
	close(release)
	if err = <-client; err != nil {
		t.Fatal(err)
	}
	persisted, err := s.Events(ctx, o.Principal(), o.Run, 0, 100)
	if err != nil || len(persisted) <= 64 || !reflect.DeepEqual(persisted, replay) {
		t.Fatal("replay diverged", len(persisted), len(replay), err)
	}
	var text strings.Builder
	terminals := 0
	for i, event := range replay {
		if event.Sequence != int64(i+1) {
			t.Fatal("gap", i, event.Sequence)
		}
		switch event.Kind {
		case "text_chunk":
			var b struct{ Data struct{ Text string } }
			if err = json.Unmarshal(event.Body, &b); err != nil {
				t.Fatal(err)
			}
			text.WriteString(b.Data.Text)
		case "workflow_finished":
			terminals++
		}
	}
	if text.String() != want || terminals != 1 || effects.Load() != 1 || bill.reserves.Load() != 1 || bill.reports.Load() != 1 || bill.releases.Load() != 0 {
		t.Fatal("text, terminal, tool, reserves, reports, releases", text.String(), terminals, effects.Load(), bill.reserves.Load(), bill.reports.Load(), bill.releases.Load())
	}
}

func redeliver(t *testing.T, ctx context.Context, w usecase.Worker, id string) {
	t.Helper()
	var claimed atomic.Int32
	errs := make(chan error, 8)
	for range cap(errs) {
		go func() {
			ok, err := w.RunOnce(ctx, id)
			if ok {
				claimed.Add(1)
			}
			errs <- err
		}()
	}
	for range cap(errs) {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if claimed.Load() != 1 {
		t.Fatal("worker claims", claimed.Load())
	}
}

func stopDuringResume(t *testing.T) {
	_, s, o, task, token := preparePythonPause(t, "resume")
	ctx := t.Context()
	if err := s.ImportPause(ctx, o.Run, true); err != nil {
		t.Fatal(err)
	}
	bill := &chargeRecorder{}
	s.Admission.Cloud, s.Admission.SaaS = true, bill
	submitted := make(chan error, 1)
	go func() { submitted <- s.SubmitForm(ctx, o.Principal(), "debugger", token, "approve", engine.Fields{}) }()
	if err := s.Runs.Stop(ctx, o.Principal(), task); err != nil {
		t.Fatal(err)
	}
	if err := <-submitted; err != nil && !errors.Is(err, domain.ErrFormExpired) {
		t.Fatal(err)
	}
	redeliver(t, ctx, s.Worker(), o.Run)
	row, err := s.Runs.Get(ctx, o.Principal(), o.Run)
	if err != nil || row.Status != "stopped" || row.Finished == nil {
		t.Fatal(row.Status, row.Error, err)
	}
	_, events := workflowtest.ReadFrames(t, s, o)
	if len(events["workflow_finished"]) != 1 || len(events["node_started"]) != 0 || len(events["text_chunk"]) != 0 || bill.reserves.Load()+bill.reports.Load()+bill.releases.Load() != 0 {
		t.Fatal("stopped pause was resumed or charged")
	}
}
