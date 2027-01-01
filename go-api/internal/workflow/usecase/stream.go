package usecase

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type EventReader interface {
	Events(context.Context, domain.Principal, string, int64, int) ([]domain.StreamEvent, error)
	StreamState(context.Context, domain.Principal, string, bool, bool) (domain.StreamState, error)
}

type Subscription struct {
	Reader                       EventReader
	Chat                         *domain.Reply
	Principal                    domain.Principal
	ID, Origin                   string
	ContinueOnPause, NodeDetails bool
	Heartbeat, Idle              time.Duration
}

type Send func(domain.StreamEvent) error

// Snapshot captures the event cursor and the rows at one PostgreSQL read
// boundary. Only the initiating user may reconnect. Frames sent afterwards
// cannot fall into a gap between reading the snapshot and subscribing.
func (s Subscription) Snapshot(ctx context.Context, include bool) (domain.StreamState, []domain.StreamEvent, error) {
	state, err := s.Reader.StreamState(ctx, s.Principal, s.ID, include, s.NodeDetails && s.Origin == "debugger")
	if err != nil {
		return domain.StreamState{}, nil, err
	}
	r := state.Run
	if r.Terminal() {
		// The terminal-only endpoint uses the run id as its task hint.
		r.Task = r.Owner.Run
		var outputs engine.Fields
		_ = json.Unmarshal(r.Outputs, &outputs)
		done, err := FinishFrame(r, state.Creator, outputFiles(outputs))
		if err != nil {
			return state, nil, err
		}
		return state, []domain.StreamEvent{done}, nil
	}
	c := domain.Change{Events: []domain.StreamEvent{{Kind: "ping"}}}
	if !include {
		return state, c.Events, nil
	}
	j := domain.Job{Execution: domain.Execution{Owner: r.Owner, Task: cmp.Or(r.Task, r.Owner.Run), Origin: s.Origin}}
	err = emitFrame(&c, j, "workflow_started", engine.Fields{"id": r.Owner.Run, "workflow_id": r.Owner.Workflow, "inputs": r.Inputs, "created_at": r.Created.Unix(), "reason": "initial"})
	if err != nil {
		return state, nil, err
	}
	if state.Chat != nil {
		if err = emitFrame(&c, j, "message_replace", engine.Fields{"answer": state.Chat.Answer}); err != nil {
			return state, nil, err
		}
	}
	for _, n := range state.Nodes {
		data := nodeData(n.NodeRecord, lineage{iteration: n.Iteration, loop: n.Loop})
		delete(data, "inputs_truncated")
		data["predecessor_node_id"] = nil
		data["extras"] = engine.Fields{}
		if n.Details != nil && s.NodeDetails && s.Origin == "debugger" {
			for _, key := range []string{"predecessor_node_id", "inputs", "inputs_truncated", "extras"} {
				data[key] = n.Details[key]
			}
			data["agent_strategy"] = nil
		}
		if err = emitFrame(&c, j, "node_started", data); err != nil {
			return state, nil, err
		}
		if n.Status == "running" {
			continue
		}
		delete(data, "extras")
		var finished any = n.Created.Unix()
		if !n.Finished.IsZero() {
			finished = n.Finished.Unix()
		}
		maps.Copy(data, engine.Fields{"process_data": nil, "outputs": nil, "error": nil, "execution_metadata": nil, "files": []any{}, "status": n.Status, "elapsed_time": n.Elapsed, "finished_at": finished})
		if n.Details != nil && s.NodeDetails && s.Origin == "debugger" {
			delete(data, "agent_strategy")
			for _, key := range []string{"process_data", "process_data_truncated", "outputs", "outputs_truncated", "error", "execution_metadata"} {
				data[key] = n.Details[key]
			}
		}
		if err = emitFrame(&c, j, "node_finished", data); err != nil {
			return state, nil, err
		}
	}
	if len(state.Forms)+len(state.Waits) > 0 {
		frames, err := PauseFrames(j, r, state.Forms, state.Waits...)
		if err != nil {
			return state, nil, err
		}
		c.Events = append(c.Events, frames...)
	}
	return state, c.Events, nil
}

// Follow reads bounded batches. Slow or disconnected consumers hold no
// transaction or worker lease, and never cancel workflow execution.
func (s Subscription) Follow(ctx context.Context, after int64, initial []domain.StreamEvent, send Send) error {
	heartbeat := s.Heartbeat
	if heartbeat <= 0 {
		heartbeat = 10 * time.Second
	}
	idle := s.Idle
	if idle <= 0 {
		idle = 5 * time.Minute
	}
	lastData, lastPing := time.Now(), time.Now()
	forward := func(events []domain.StreamEvent) (bool, error) {
		for _, ev := range events {
			if ctx.Err() != nil {
				return true, ctx.Err()
			}
			if s.Origin == "web-app" {
				var err error
				ev, err = publicFrame(ev)
				if err != nil {
					return true, err
				}
			}
			converted, err := ChatFrame(s.Chat, ev)
			if err != nil {
				return true, err
			}
			if err := send(converted); err != nil {
				return true, err
			}
			if ev.Kind == "workflow_finished" || ev.Kind == "error" || ev.Kind == "workflow_paused" && !s.ContinueOnPause {
				return true, nil
			}
			lastData, lastPing = time.Now(), time.Now()
		}
		return false, nil
	}
	if done, err := forward(initial); done {
		return err
	}
	delay := 10 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		events, err := s.Reader.Events(ctx, s.Principal, s.ID, after, 64)
		if err != nil {
			return err
		}
		if len(events) > 0 {
			if done, err := forward(events); done {
				return err
			}
			after = events[len(events)-1].Sequence
			delay = 10 * time.Millisecond
			continue
		}
		if time.Since(lastData) >= idle {
			return nil
		}
		if time.Since(lastPing) >= heartbeat {
			if err = send(domain.StreamEvent{Kind: "ping"}); err != nil {
				return err
			}
			lastPing = time.Now()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(delay, heartbeat-time.Since(lastPing), idle-time.Since(lastData))):
		}
		delay = min(250*time.Millisecond, delay*2)
	}
}

// Wait shares the blocking result contract between the Service API and MCP.
// It follows the persisted stream, including a possible human input pause.
func (s Subscription) Wait(ctx context.Context, e domain.Execution) (engine.Fields, error) {
	var terminal domain.StreamEvent
	s.Idle = 24 * time.Hour
	if err := s.Follow(ctx, 0, nil, func(event domain.StreamEvent) error { terminal = event; return nil }); err != nil {
		return nil, err
	}
	return Blocking(domain.Run{Owner: e.Owner, Task: e.Task}, terminal)
}

func Blocking(r domain.Run, terminal domain.StreamEvent) (engine.Fields, error) {
	var frame struct{ Data engine.Fields }
	decoder := json.NewDecoder(bytes.NewReader(terminal.Body))
	decoder.UseNumber()
	if decoder.Decode(&frame) != nil || frame.Data == nil {
		return nil, domain.ErrRunConflict
	}
	d := frame.Data
	data := engine.Fields{"id": r.Owner.Run, "workflow_id": r.Owner.Workflow, "status": d["status"], "outputs": d["outputs"], "error": d["error"], "elapsed_time": d["elapsed_time"],
		"total_tokens": d["total_tokens"], "total_steps": d["total_steps"], "created_at": d["created_at"], "finished_at": d["finished_at"]}
	switch terminal.Kind {
	case "workflow_paused":
		data["paused_nodes"], data["reasons"] = d["paused_nodes"], d["reasons"]
	case "workflow_finished":
	default:
		return nil, domain.ErrRunConflict
	}
	return engine.Fields{"task_id": r.Task, "workflow_run_id": r.Owner.Run, "data": data}, nil
}
