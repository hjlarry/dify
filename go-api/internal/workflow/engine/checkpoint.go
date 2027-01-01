package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"
)

var ErrCheckpoint = errors.New("invalid or incompatible workflow checkpoint")

const (
	checkpointVersion  = "go-graphon/1"
	maxCheckpointBytes = 64 << 20
)

type envelope struct {
	Version string
	Digest  string
	Data    json.RawMessage
}

type checkpoint struct {
	Progress                         bool         `json:",omitempty"`
	Stream                           *savedStream `json:",omitempty"`
	RunID                            string
	Sequence                         int64
	Elapsed, MaxTime                 time.Duration
	MaxSteps, TotalSteps, Exceptions int
	Usage                            Usage
	Frames                           []savedFrame
	Ready                            []string
	Pauses                           []savedPause
	Retries                          []savedRetry
}

type savedPause struct{ Frame, Node, ID, Session, WaitType string }
type savedRetry struct {
	Frame, Node, ID  string
	Attempt          int
	Delay            time.Duration
	Error, ErrorType string
	Result           savedResult
}

type savedFrame struct {
	DeferredIDs      map[string]string `json:",omitempty"`
	Parent, Caller   string
	Index            int
	Opened           int64
	Break            bool
	Group            *savedGroup `json:",omitempty"`
	ID, Plan         string
	Variables        json.RawMessage
	Outputs          savedFields
	Order            []string
	Edges            map[string]EdgeState
	Completed, Ready []string
	Steps            int
	Usage            Usage
}

type savedFields map[string]savedOutput
type savedOutput struct {
	Kind  Kind
	Data  json.RawMessage
	Files [][]any `json:",omitempty"`
	Typed bool    `json:",omitempty"`
}

type savedResult struct {
	Inputs, Outputs, Process, Metadata savedFields
	Handle                             string
	Usage                              Usage
	Order                              []string
}

func saveOutput(raw any) (savedOutput, error) {
	_, typed := raw.(Value)
	v, err := NewValue(raw)
	if err != nil {
		return savedOutput{}, err
	}
	s := savedOutput{Kind: v.kind, Data: json.RawMessage(v.order.scalar(v.data, true, false)), Typed: typed}
	if v.kind != FileKind && v.kind != ArrayFile {
		collectPaths(v.data, nil, &s.Files)
	}
	return s, nil
}

func saveFields(fields Fields) (savedFields, error) {
	if fields == nil {
		return nil, nil
	}
	s := savedFields{}
	for k, v := range fields {
		output, err := saveOutput(v)
		if err != nil {
			return nil, err
		}
		s[k] = output
	}
	return s, nil
}

func (s savedFields) fields() (Fields, error) {
	if s == nil {
		return nil, nil
	}
	out := Fields{}
	for k, v := range s {
		if v.Kind == "" {
			return nil, ErrCheckpoint
		}
		value, err := decodeValue(v.Kind, v.Data, v.Files)
		if err != nil {
			return nil, ErrCheckpoint
		}
		out[k] = value
		if !v.Typed {
			out[k] = value.Raw()
		}
	}
	return out, nil
}

func saveResult(r Result) (savedResult, error) {
	s := savedResult{Handle: r.Handle, Usage: r.Usage, Order: r.Order}
	var err error
	for _, field := range []struct {
		dst *savedFields
		src Fields
	}{{&s.Inputs, r.Inputs}, {&s.Outputs, r.Outputs}, {&s.Process, r.Process}, {&s.Metadata, r.Metadata}} {
		if *field.dst, err = saveFields(field.src); err != nil {
			return savedResult{}, err
		}
	}
	return s, nil
}

func (s savedResult) result() (Result, error) {
	r := Result{Handle: s.Handle, Usage: s.Usage, Order: s.Order}
	var err error
	for _, field := range []struct {
		dst *Fields
		src savedFields
	}{{&r.Inputs, s.Inputs}, {&r.Outputs, s.Outputs}, {&r.Process, s.Process}, {&r.Metadata, s.Metadata}} {
		if *field.dst, err = field.src.fields(); err != nil {
			return Result{}, err
		}
	}
	return r, nil
}

// Pin the compiled entry, config, version dispatch and all descendant graphs.
// A later publication of the same app must not pick up an old run.
func (p *Plan) fingerprint() string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	var walk func(*Plan)
	walk = func(plan *Plan) {
		_ = enc.Encode(plan.root)
		_ = enc.Encode(plan.edges)
		_ = enc.Encode(plan.order)
		for _, id := range plan.order {
			n := plan.nodes[id]
			_ = enc.Encode(n.Definition)
			_ = enc.Encode(n.config)
			if n.child != nil {
				walk(n.child)
			}
		}
	}
	walk(p)
	return hex.EncodeToString(h.Sum(nil))
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func encodeCheckpoint(c *checkpoint) ([]byte, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, ErrCheckpoint
	}
	b, err := json.Marshal(envelope{Version: checkpointVersion, Data: raw, Digest: digest(raw)})
	if err != nil || len(b) > maxCheckpointBytes {
		return nil, ErrCheckpoint
	}
	return b, nil
}

func decodeCheckpoint(b []byte) (*checkpoint, error) { return decodeState(b, false) }
func decodeState(b []byte, progress bool) (*checkpoint, error) {
	var e envelope
	if len(b) > maxCheckpointBytes || json.Unmarshal(b, &e) != nil || e.Version != checkpointVersion || e.Digest != digest(e.Data) {
		return nil, ErrCheckpoint
	}
	var c checkpoint
	d := json.NewDecoder(bytes.NewReader(e.Data))
	d.UseNumber()
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || c.RunID == "" || c.Sequence < 0 || c.Elapsed < 0 || c.MaxTime < 0 || c.MaxSteps < 0 || c.Progress != progress || (len(c.Pauses) == 0) != progress || c.TotalSteps <= 0 || c.Exceptions < 0 || !validUsage(c.Usage) {
		return nil, ErrCheckpoint
	}
	return &c, nil
}

func validUsage(u Usage) bool { return u.Total >= 0 && u.Prompt >= 0 && u.Completion >= 0 }

func (r *run) orderedFrames() []*frame {
	frames := slices.Collect(maps.Values(r.frames))
	slices.SortFunc(frames, func(a, b *frame) int { return int(a.opened - b.opened) })
	return frames
}

func (r *run) checkpoint(progress bool) ([]byte, error) {
	c := &checkpoint{RunID: r.outcome.RunID, Sequence: r.sequence + 1, MaxTime: r.engine.MaxTime, MaxSteps: r.engine.MaxSteps, Usage: r.outcome.Usage, Exceptions: r.outcome.Exceptions, TotalSteps: r.outcome.TotalSteps}
	if progress {
		c.Progress = true
		c.Sequence = r.sequence
	}
	seen := map[childGroup]bool{}
	for _, f := range r.orderedFrames() {
		if f.failure != nil {
			return nil, ErrCheckpoint
		}
		pool, err := f.pool.Snapshot()
		if err != nil {
			return nil, err
		}
		outputs, err := saveFields(f.outputs)
		if err != nil {
			return nil, err
		}
		sf := savedFrame{ID: f.id, Plan: f.schedule.plan.fingerprint(), Variables: pool, Edges: f.schedule.edges, Ready: f.schedule.ready, Usage: f.usage, Steps: f.steps, Outputs: outputs, Order: f.outputOrder}
		if f.parent != nil {
			sf.Parent, sf.Caller, sf.Index, sf.Opened, sf.Break = f.parent.id, f.caller.ID, f.index, f.opened, f.breakLoop
			if !seen[f.group] {
				seen[f.group] = true
				sf.Group, err = saveGroup(f)
				if err != nil {
					return nil, err
				}
			}
		}
		for id, call := range f.resuming {
			if sf.DeferredIDs == nil {
				sf.DeferredIDs = map[string]string{}
			}
			sf.DeferredIDs[id] = call.ID
		}
		for _, id := range f.schedule.plan.order {
			if progress := f.schedule.nodes[id]; progress != nil && progress.stage == finished {
				sf.Completed = append(sf.Completed, id)
			}
		}
		c.Frames = append(c.Frames, sf)
	}
	for _, f := range r.ready {
		c.Ready = append(c.Ready, f.id)
	}
	for _, q := range r.outcome.Reasons {
		c.Pauses = append(c.Pauses, savedPause{Frame: q.FrameID, Node: q.NodeID, ID: q.InvocationID, Session: q.SessionID, WaitType: q.WaitType})
	}
	now := time.Now()
	for _, t := range r.retries {
		result, err := saveResult(t.event.Result)
		if err != nil {
			return nil, err
		}
		c.Retries = append(c.Retries, savedRetry{Frame: t.call.FrameID, Node: t.call.Node.ID, ID: t.call.ID, Attempt: t.call.Attempt, Delay: max(0, t.due.Sub(now)), Error: t.event.Error, ErrorType: t.event.ErrorType, Result: result})
	}
	if r.stream != nil {
		c.Stream = r.stream.snapshot()
	}
	c.Elapsed = time.Since(r.started)
	return encodeCheckpoint(c)
}

// CheckpointPool gives the host a detached root pool to validate ownership
// and rebind file references. It never exposes a running dispatcher's pool.
func CheckpointPool(plan *Plan, runID string, data []byte) (*Pool, error) {
	c, err := decodeCheckpoint(data)
	if err != nil || plan == nil || c.RunID != runID || len(c.Frames) == 0 || c.Frames[0].ID != "root" || c.Frames[0].Plan != plan.fingerprint() {
		return nil, ErrCheckpoint
	}
	pool, err := RestorePool(c.Frames[0].Variables)
	if err != nil {
		return nil, ErrCheckpoint
	}
	return pool, nil
}

// SavedUsage lets the host close a stopped or interrupted job without
// dispatching a node or exposing the variable pool.
func SavedUsage(runID string, data []byte, progress bool) (Outcome, error) {
	c, err := decodeState(data, progress)
	if err != nil || c.RunID != runID || len(c.Frames) == 0 || c.Frames[0].ID != "root" {
		return Outcome{}, ErrCheckpoint
	}
	return Outcome{RunID: runID, Elapsed: c.Elapsed, Steps: c.Frames[0].Steps, TotalSteps: c.TotalSteps, Usage: c.Usage, Exceptions: c.Exceptions}, nil
}

// PausedSessions exposes the stable frame and execution bindings for host
// validation without exposing variables or other checkpoint contents.
func PausedSessions(runID string, data []byte) ([]PauseReason, error) {
	c, err := decodeCheckpoint(data)
	if err != nil || c.RunID != runID || len(c.Pauses) == 0 {
		return nil, ErrCheckpoint
	}
	reasons := make([]PauseReason, 0, len(c.Pauses))
	for _, p := range c.Pauses {
		kind := "hitl_required"
		if p.WaitType != "" {
			kind = "external_wait"
		}
		reasons = append(reasons, PauseReason{Type: kind, WaitType: p.WaitType, FrameID: p.Frame, InvocationID: p.ID, SessionID: p.Session, NodeID: p.Node})
	}
	return reasons, nil
}
