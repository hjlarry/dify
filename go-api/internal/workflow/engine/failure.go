package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	failBranch   = "fail-branch"
	defaultValue = "default-value"
)

type failurePolicy struct {
	retries  int
	delay    time.Duration
	strategy string
	defaults []Write
}

func (n *Node) readFailurePolicy() error {
	var cfg struct {
		Strategy string `json:"error_strategy"`
		Retry    struct {
			Max      int   `json:"max_retries"`
			Enabled  bool  `json:"retry_enabled"`
			Interval int64 `json:"retry_interval"`
		} `json:"retry_config"`
		Defaults []struct {
			Key   string `json:"key"`
			Type  Kind   `json:"type"`
			Value any    `json:"value"`
		} `json:"default_value"`
	}
	if err := n.Decode(&cfg); err != nil {
		return err
	}
	if cfg.Strategy != "" && cfg.Strategy != failBranch && cfg.Strategy != defaultValue {
		return fmt.Errorf("unsupported error strategy %q", cfg.Strategy)
	}
	p := failurePolicy{strategy: cfg.Strategy}
	if cfg.Retry.Enabled && n.Retryable {
		if cfg.Retry.Interval < 0 || cfg.Retry.Interval > math.MaxInt64/int64(time.Millisecond) || cfg.Retry.Max < 0 {
			return errors.New("invalid retry settings")
		}
		p.delay = time.Duration(cfg.Retry.Interval) * time.Millisecond
		p.retries = cfg.Retry.Max
	}
	for _, d := range cfg.Defaults {
		v, err := parseDefault(d.Type, d.Value)
		if err != nil {
			return fmt.Errorf("invalid default for %s: %w", d.Key, err)
		}
		p.defaults = append(p.defaults, Write{Selector: Selector{n.ID, d.Key}, Value: v})
	}
	n.failure = p
	return nil
}

func parseDefault(kind Kind, raw any) (Value, error) {
	switch kind {
	case String, Number, Boolean, Object, ArrayString, ArrayNumber, ArrayBoolean, ArrayObject:
	case ArrayFile:
		return NewValue(raw)
	default:
		return Value{}, ErrType
	}
	if s, ok := raw.(string); ok && kind != String {
		if kind == Number {
			n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
			if err != nil {
				return Value{}, err
			}
			raw = n
		} else {
			d := json.NewDecoder(strings.NewReader(s))
			d.UseNumber()
			if !json.Valid([]byte(s)) || d.Decode(&raw) != nil {
				return Value{}, ErrType
			}
		}
	}
	v, err := Typed(kind, raw)
	if err != nil {
		return Value{}, err
	}
	// The failure strategy returns raw values. Empty arrays are re-inferred
	// when they are committed to the pool.
	return NewValue(v.Raw())
}

// Defaults returns the validated, typed values for hosts that complete a
// single-step debug execution after the dispatcher has returned.
func (n Node) Defaults() Fields {
	values := Fields{}
	for _, d := range n.failure.defaults {
		values[d.Selector[1]] = d.Value.Raw()
	}
	return values
}

func (p failurePolicy) recover(out Result, failure *NodeError) Result {
	metadata := copyFields(out.ExceptionMetadata)
	if metadata == nil {
		metadata = Fields{}
	}
	metadata["error_strategy"] = p.strategy
	result := Result{Handle: "source", Inputs: out.Inputs, Process: out.Process, Metadata: metadata, Outputs: Fields{}}
	add := func(key string, value any) {
		if _, ok := result.Outputs[key]; !ok {
			result.Order = append(result.Order, key)
		}
		result.Outputs[key] = value
	}
	if p.strategy == failBranch {
		result.Handle = failBranch
	} else {
		for _, d := range p.defaults {
			add(d.Selector[1], d.Value.Raw())
		}
	}
	add("error_message", failure.Message)
	add("error_type", failure.Type)
	return result
}

// Waiting retries occupy neither a worker nor a goroutine. Only the
// dispatcher accesses this queue and the earliest due time drives its timer.
type retry struct {
	due   time.Time
	call  Invocation
	event Event
}

func (r *run) fail(f *frame, in Invocation, out Result, err error) error {
	r.outcome.Exceptions++
	failure := nodeError(err)
	event := in.event(NodeRunFailed)
	if out.Inputs == nil {
		out.Inputs = Fields{}
	}
	if out.Outputs == nil {
		out.Outputs = Fields{}
	}
	event.ErrorType, event.Error, event.Result, event.Status = failure.Type, failure.Message, out, Failed
	p := in.Node.failure
	if f.failure == nil && !failure.Uncertain && in.Attempt <= p.retries {
		event.Kind = NodeRunRetry
		event.RetryIndex = in.Attempt
		in.Attempt++
		next := retry{due: time.Now().Add(p.delay), call: in, event: event}
		i, _ := slices.BinarySearchFunc(r.retries, next, func(a, b retry) int { return a.due.Compare(b.due) })
		r.retries = slices.Insert(r.retries, i, next)
		return nil
	}
	if !failure.Uncertain && p.strategy != "" {
		event.Kind, event.Status, event.ErrorType = NodeRunException, Exception, ""
		event.Result = p.recover(out, failure)
		return r.complete(f, in, event)
	}
	if e := r.publish(event); e != nil {
		return e
	}
	if f.parent == nil {
		return err
	}
	if f.hidden {
		// Hidden failures are propagated by the calling node. Do not count
		// the same unhandled failure again at each workflow boundary.
		r.outcome.Exceptions--
	}
	f.pending--
	if f.failure == nil {
		f.failure = err
		r.retries = slices.DeleteFunc(r.retries, func(next retry) bool {
			if next.call.FrameID != f.id {
				return false
			}
			f.pending--
			return true
		})
	}
	return r.settle(f)
}
