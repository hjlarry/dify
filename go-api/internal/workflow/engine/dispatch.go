package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
)

type Engine struct {
	// Progress acknowledges a recoverable boundary after all active attempts
	// settle. A slow or failed write blocks dispatch of the next effect.
	Progress func(context.Context, []byte) error
	// Visible receives only ordered reply chunks. Its cursor is included in
	// checkpoints, independently of the raw event sink passed to Run/Resume.
	Visible        Sink
	MaxBufferBytes int
	// Resume hooks rebuild pure predicates and reauthorize workflow-tool
	// versions without calling the suspended node's executor.
	// FileURL reauthorizes files and refreshes ephemeral links on restore.
	FileURL        func(context.Context, File) (string, error)
	ResumeLoop     func(Node) (LoopPredicate, error)
	ResumeWorkflow func(context.Context, Invocation, string) (Subworkflow, error)
	// RunID pins an external run id. A new run defaults to a generated id.
	RunID       string
	Registry    Registry
	Parallelism int
	// Zero disables a limit. A step is a dispatched attempt, including retries.
	MaxSteps int
	MaxTime  time.Duration
}

type frame struct {
	resuming    map[string]Invocation
	parent      *frame
	caller      Invocation
	group       childGroup
	index       int
	opened      int64
	failure     error
	breakLoop   bool
	depth       int
	source      string
	outputOrder []string
	hidden      bool
	id          string
	schedule    *schedule
	pool        *Pool
	outputs     Fields
	registry    Registry
	enqueued    bool
	pending     int
	usage       Usage
	steps       int
}

type run struct {
	stream      *ResponseStream
	resumed     bool
	forms       map[*frame]map[string]bool
	engine      Engine
	ctx         context.Context
	observerCtx context.Context
	cancel      context.CancelCauseFunc
	sink        Sink
	sequence    int64
	outcome     Outcome
	messages    chan message
	workers     sync.WaitGroup
	active      map[string]Invocation
	root        *frame
	frames      map[string]*frame
	ready       []*frame
	retries     []retry
	started     time.Time
}

func (e Engine) Run(ctx context.Context, p *Plan, vars *Pool, sink Sink) (Outcome, error) {
	return e.execute(ctx, p, vars, nil, sink)
}

// Resume creates a new dispatcher. It validates the complete checkpoint before
// publishing a start event or invoking any node.
func (e Engine) Resume(ctx context.Context, p *Plan, data []byte, sink Sink) (Outcome, error) {
	cp, err := decodeCheckpoint(data)
	if err != nil {
		return Outcome{}, err
	}
	return e.execute(ctx, p, nil, cp, sink)
}

// Recover restarts after an interrupted delivery. It cannot consume a
// human-input pause, which requires the host's separate submission flow.
func (e Engine) Recover(ctx context.Context, p *Plan, data []byte, sink Sink) (Outcome, error) {
	cp, err := decodeState(data, true)
	if err != nil {
		return Outcome{}, err
	}
	return e.execute(ctx, p, nil, cp, sink)
}

func (e Engine) execute(ctx context.Context, p *Plan, vars *Pool, cp *checkpoint, sink Sink) (Outcome, error) {
	if p == nil {
		return Outcome{}, errors.New("missing execution plan")
	}
	if vars == nil {
		vars = NewPool(p.Namespaces()...)
	}
	if e.Parallelism <= 0 {
		e.Parallelism = 4
	}
	if e.MaxTime < 0 || e.MaxSteps < 0 {
		return Outcome{}, errors.New("invalid execution limits")
	}
	started := time.Now()
	if cp != nil {
		if e.RunID != "" && e.RunID != cp.RunID {
			return Outcome{}, ErrCheckpoint
		}
		e.RunID = cp.RunID
		started = started.Add(-cp.Elapsed)
		if cp.MaxTime > 0 && (e.MaxTime == 0 || e.MaxTime > cp.MaxTime) {
			e.MaxTime = cp.MaxTime
		}
		if cp.MaxSteps > 0 && (e.MaxSteps == 0 || e.MaxSteps > cp.MaxSteps) {
			e.MaxSteps = cp.MaxSteps
		}
	}
	if e.RunID == "" {
		e.RunID = uuid.NewString()
	}
	parent := ctx
	if e.MaxTime > 0 {
		var stop context.CancelFunc
		parent, stop = context.WithDeadlineCause(ctx, started.Add(e.MaxTime), errTimeLimit)
		defer stop()
	}
	runCtx, cancel := context.WithCancelCause(parent)
	r := &run{engine: e, started: started, ctx: runCtx, observerCtx: ctx, cancel: cancel, sink: sink, messages: make(chan message), active: map[string]Invocation{},
		outcome: Outcome{RunID: e.RunID}, root: &frame{id: "root", schedule: newSchedule(p), pool: vars, outputs: Fields{}, registry: e.Registry}}
	r.frames = map[string]*frame{r.root.id: r.root}
	defer func() {
		cancel(nil)
		r.workers.Wait()
	}()
	if cp != nil {
		if err := r.restore(p, cp); err != nil {
			return Outcome{}, err
		}
	} else {
		r.enqueue(r.root)
	}
	if e.Visible != nil || cp != nil && cp.Stream != nil {
		r.stream = NewResponseStream(p, e.Visible)
		if e.MaxBufferBytes > 0 {
			r.stream.MaxBufferBytes = e.MaxBufferBytes
		}
		if cp != nil {
			if cp.Stream == nil {
				return Outcome{}, ErrCheckpoint
			}
			if err := r.stream.restore(cp.Stream, r.frames, e.RunID); err != nil {
				return Outcome{}, err
			}
		}
	}
	return r.start()
}

func (r *run) publish(e Event) error {
	if f := r.frames[e.FrameID]; f != nil && f.parent != nil {
		e.Hidden = f.hidden
		e.SourceID = f.source
		e.ContainerID, e.ContainerInvocationID = f.caller.Node.ID, f.caller.ID
		if e.Kind == FrameStarted {
			e.ParentFrameID = f.parent.id
			e.Index = f.index
			if _, independent := f.group.(*subworkflowRun); independent {
				e.RootID = ""
				e.Index = -1
			}
		}
	}
	r.sequence++
	e.Sequence, e.RunID = r.sequence, r.outcome.RunID
	ctx := r.ctx
	if e.Kind == FrameFinished || e.Terminal() {
		ctx = r.observerCtx
	}
	if r.sink != nil {
		if err := r.sink(ctx, e.copy()); err != nil {
			return err
		}
	}
	if r.stream != nil {
		return r.stream.Observe(ctx, e)
	}
	return nil
}

func (r *run) start() (Outcome, error) {
	f := r.root
	reason := "initial"
	if r.resumed {
		reason = "resumption"
	}
	err := r.publish(Event{Kind: GraphRunStarted, Reason: reason})
	opened := false
	if err == nil {
		err = r.publish(Event{Kind: FrameStarted, FrameID: f.id, RootID: f.schedule.plan.root, Reason: reason, Writes: f.pool.OrderedEntries()})
		opened = err == nil
	}
	if err == nil && r.resumed {
		for _, child := range r.orderedFrames()[1:] {
			err = r.publish(Event{Kind: FrameStarted, FrameID: child.id, RootID: child.schedule.plan.root, Reason: reason, Writes: child.pool.OrderedEntries()})
			if err != nil {
				break
			}
		}
	}
	if err == nil {
		err = r.drive()
	}
	var data []byte
	if err == nil && len(r.outcome.Reasons) > 0 {
		data, err = r.checkpoint(false)
	}
	aborted := r.ctx.Err() != nil
	if aborted {
		err = context.Cause(r.ctx)
		if errors.Is(err, errTimeLimit) {
			err = &AbortError{Reason: fmt.Sprintf("Maximum execution time exceeded: %.2fs > %gs", time.Since(r.started).Seconds(), r.engine.MaxTime.Seconds()), Cause: context.DeadlineExceeded}
		}
	}
	if err != nil {
		r.cancel(err)
	}
	r.workers.Wait()
	o := r.outcome
	o.Outputs = copyFields(f.outputs)
	o.OutputOrder = slices.Clone(f.outputOrder)
	o.Elapsed = time.Since(r.started)
	terminal := GraphRunSucceeded
	o.Status = Succeeded
	if err != nil {
		o.Status, terminal, o.Error = Failed, GraphRunFailed, err.Error()
		if aborted {
			o.Status, terminal = Aborted, GraphRunAborted
		}
	}
	if err != nil {
		r.finishOpenChildren(o.Status, o.Error)
	}
	if err == nil && data != nil {
		o.Status, terminal, o.Checkpoint = Paused, GraphRunPaused, data
	} else {
		o.Reasons = nil
	}
	if opened && o.Status != Paused {
		if cause := r.publish(Event{Kind: FrameFinished, FrameID: f.id, Status: o.Status, Error: o.Error}); cause != nil && err == nil {
			err = cause
			o.Status, terminal, o.Error = Failed, GraphRunFailed, err.Error()
		}
	}
	if err == nil && o.Status != Paused && o.Exceptions > 0 {
		terminal, o.Status = GraphRunPartialSucceeded, PartialSucceeded
	}
	end := Event{Kind: terminal, Outcome: o, Status: o.Status, Error: o.Error}
	if aborted {
		end.Reason = o.Error
	}
	if cause := r.publish(end); cause != nil && err == nil {
		err = cause
	}
	return o, err
}

// Each frame has one queue position regardless of how many nodes are
// ready. Pop one node, then return the frame to the back of the queue.
func (r *run) enqueue(f *frame) {
	if !f.enqueued && len(f.schedule.ready) > 0 {
		f.enqueued = true
		r.ready = append(r.ready, f)
	}
}

func (r *run) drive() error {
	if r.overSteps() {
		r.cancel(Stop(fmt.Sprintf("Maximum execution steps exceeded: %d > %d", r.outcome.TotalSteps, r.engine.MaxSteps)))
		return context.Cause(r.ctx)
	}
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		var wake <-chan time.Time
		for len(r.active) < r.engine.Parallelism && !r.overSteps() {
			if r.forms == nil && len(r.retries) > 0 && time.Until(r.retries[0].due) <= 0 {
				next := r.retries[0]
				r.retries[0] = retry{}
				r.retries = r.retries[1:]
				if err := r.dispatch(next.call, next.event); err != nil {
					return err
				}
				continue
			}
			f := r.nextFrame()
			if f == nil {
				break
			}
			f.enqueued = false
			if err := r.launch(f); err != nil {
				return err
			}
		}
		if r.forms == nil && len(r.retries) > 0 && len(r.active) < r.engine.Parallelism && !r.overSteps() {
			d := time.Until(r.retries[0].due)
			if timer == nil {
				timer = time.NewTimer(d)
			} else {
				timer.Reset(d)
			}
			wake = timer.C
		}
		if len(r.active) == 0 && r.forms != nil {
			return nil
		}
		if len(r.active) == 0 && len(r.retries) == 0 {
			if len(r.frames) != 1 || !r.root.schedule.complete() {
				return errors.New("execution stalled with unresolved nodes")
			}
			return nil
		}
		select {
		case <-r.ctx.Done():
			return context.Cause(r.ctx)
		case <-wake:
			continue
		case m := <-r.messages:
			if err := r.receive(m); err != nil {
				return err
			}
			// Graphon checks the strict '>' boundary at node completion.
			// Never prefetch a successor once the limit has been crossed.
			if m.ack == nil && r.overSteps() {
				r.cancel(Stop(fmt.Sprintf("Maximum execution steps exceeded: %d > %d", r.outcome.TotalSteps, r.engine.MaxSteps)))
				return context.Cause(r.ctx)
			}
			if m.ack == nil && r.engine.Progress != nil && len(r.active) == 0 && r.forms == nil {
				data, err := r.checkpoint(true)
				if err != nil {
					return err
				}
				if err = r.engine.Progress(r.ctx, data); err != nil {
					return err
				}
			}
		}
	}
}

func (r *run) launch(f *frame) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	id := f.schedule.pop()
	r.enqueue(f)
	n := f.schedule.plan.nodes[id]
	if f.parent != nil && id == f.schedule.plan.root && (n.Type == "iteration-start" || n.Type == "loop-start") {
		if err := r.advance(f, n, "source"); err != nil {
			return err
		}
		f.schedule.nodes[id].stage = finished
		return r.settle(f)
	}
	f.pending++
	if call, ok := f.resuming[id]; ok {
		delete(f.resuming, id)
		return r.dispatch(call, call.event(NodeRunStarted))
	}
	call := Invocation{RunID: r.outcome.RunID, FrameID: f.id, ID: uuid.NewString(), Node: n, Attempt: 1, Depth: f.depth, Variables: view{f.pool}}
	return r.dispatch(call, call.event(NodeRunStarted))
}

func (r *run) dispatch(call Invocation, event Event) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if err := r.publish(event); err != nil {
		return err
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	f := r.frames[call.FrameID]
	r.outcome.TotalSteps++
	f.steps++
	if f == r.root {
		r.outcome.Steps++
	}
	fn := f.registry[Key{call.Node.Type, call.Node.Version}]
	call.path = f.path()
	r.active[call.ID] = call
	r.workers.Go(func() { execute(r.ctx, call, fn, r.messages) })
	return nil
}

func (r *run) receive(m message) error {
	in, ok := r.active[m.call.ID]
	if !ok || in.Attempt != m.call.Attempt {
		return errors.New("unexpected node completion")
	}
	if m.ack != nil {
		e := in.event(NodeRunStreamChunk)
		e.Chunk = m.chunk
		if m.chunk.AgentLog != nil {
			e.Kind, e.AgentLog, e.Chunk = NodeRunAgentLog, m.chunk.AgentLog, Chunk{}
		} else if m.chunk.Reasoning {
			e.Kind = NodeRunReasoningChunk
		}
		err := r.publish(e)
		m.ack <- err
		return err
	}
	delete(r.active, in.ID)
	f := r.frames[in.FrameID]
	if err := r.ctx.Err(); err != nil {
		return context.Cause(r.ctx)
	}
	// Only physical attempts charge the run. Parent container summaries
	// can report child usage without billing it again.
	f.usage.add(m.result.Usage)
	r.outcome.Usage.add(m.result.Usage)
	if m.err != nil {
		return r.fail(f, in, m.result, m.err)
	}
	if request := m.result.Await; request != nil {
		m.result.Await = nil
		return request.begin(r, f, in, m.result)
	}
	return r.resume(f, in, m.result)
}

func outputWrites(id string, result Result) ([]Write, error) {
	order := result.Order
	if len(order) == 0 {
		order = slices.Sorted(maps.Keys(result.Outputs))
	}
	if len(order) != len(result.Outputs) {
		return nil, errors.New("incomplete output order")
	}
	writes := make([]Write, 0, len(order))
	seen := map[string]bool{}
	for _, k := range order {
		raw, exists := result.Outputs[k]
		if !exists || seen[k] {
			return nil, errors.New("invalid output order")
		}
		seen[k] = true
		if current, ok := raw.(variableOutput); ok {
			if !slices.Equal(current.write.Selector, Selector{id, k}) {
				return nil, ErrSelector
			}
			writes = append(writes, current.write)
			continue
		}
		value, err := NewValue(raw)
		if err != nil {
			return nil, fmt.Errorf("output %s: %w", k, err)
		}
		writes = append(writes, Write{Selector: Selector{id, k}, Value: value})
	}
	return writes, nil
}

func (r *run) complete(f *frame, in Invocation, event Event) error {
	out := event.Result
	if event.Kind == NodeRunException && in.Node.failure.strategy == defaultValue && in.Node.Execution == Branch {
		in.Node.Execution = Executable
	}
	if in.Node.Execution == Branch && out.Handle == "" {
		return r.fail(f, in, out, &graphError{fmt.Sprintf("Branch node %s completed without selecting a branch", in.Node.ID)})
	}
	outputs, err := outputWrites(in.Node.ID, out)
	if err != nil {
		return r.fail(f, in, out, err)
	}
	batch := append(slices.Clone(out.Writes), outputs...)
	changes, err := f.pool.Apply(batch...)
	if err != nil {
		return r.fail(f, in, out, err)
	}
	if err := r.assign(f, in, changes[:len(out.Writes)], true); err != nil {
		return err
	}
	if len(outputs) > 0 {
		for i, c := range changes[len(out.Writes):] {
			outputs[i] = c.Write()
		}
		e := in.event(FrameVariablesUpdated)
		e.Writes = outputs
		if err := r.publish(e); err != nil {
			return err
		}
	}
	if err := r.advance(f, in.Node, out.Handle); err != nil {
		return err
	}
	if in.Node.Execution == Response {
		f.merge(out.Outputs, out.Order)
	}
	if in.Node.Type == "loop-end" && event.Kind == NodeRunSucceeded {
		f.breakLoop = true
	}
	f.schedule.nodes[in.Node.ID].stage = finished
	f.pending--
	if err := r.publish(event); err != nil {
		return err
	}
	return r.settle(f)
}
