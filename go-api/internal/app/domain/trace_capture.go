package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

var (
	ErrTracePayload       = errors.New(invalidTrace)
	ErrTraceClosed        = errors.New("tracing_run_not_collecting")
	ErrTraceParent        = errors.New("tracing_parent_invocation_unavailable")
	ErrInvocationConflict = errors.New("tracing_invocation_conflict")
)

type TraceOrigin struct {
	Tenant, App, Workflow string
	Kind, Source, Session string
}

type TraceSnapshot struct {
	Observed                                 time.Time
	Ref                                      TraceRunRef
	Kind, Source, Session                    string
	State, TraceID, Root                     string
	Provider, Revision                       string
	Config                                   json.RawMessage `json:"-"`
	Content, Agent, CallEnabled, CallContent bool
}

func TraceSpanID(key string) string {
	digest := sha256.Sum256([]byte("dify-application-span:" + key))
	id := hex.EncodeToString(digest[:8])
	if id == "0000000000000000" {
		return "0000000000000001"
	}
	return id
}

func traceObject(raw []byte) map[string]any {
	var out map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if !json.Valid(raw) || d.Decode(&out) != nil {
		return nil
	}
	return out
}

// Freeze the disabled decision too. Enabling capture or replacing a
// destination later must never apply retroactively to a running workflow.
func FreezeTrace(o TraceOrigin, id, traceID, raw string, configs map[string]json.RawMessage) (TraceSnapshot, error) {
	s := TraceSnapshot{Ref: TraceRunRef{Tenant: o.Tenant, App: o.App, ID: id}, TraceID: traceID, Kind: o.Kind, Source: o.Source,
		Root: TraceSpanID(o.Source), Session: o.Session, State: "not_collected", Config: json.RawMessage("{}")}
	if s.Session == "" {
		s.Session = o.Source
	}
	if chars := []rune(s.Session); len(chars) > 255 {
		s.Session = string(chars[:255])
	}
	policy := traceObject([]byte(raw))
	if policy == nil {
		policy = map[string]any{}
	}
	agent, has := policy["capture_agent"]
	s.CallEnabled = policy["enabled"] == true && (!has || agent == true)
	s.CallContent = s.CallEnabled && policy["capture_content"] == true
	frozen := map[string]any{}
	if name, ok := policy["tracing_provider"].(string); ok && policy["enabled"] == true {
		if cfg := traceObject(configs[name]); cfg != nil {
			frozen = cfg
			s.State, s.Provider, s.Config = "collecting", name, configs[name]
			s.Content, s.Agent = policy["capture_content"] == true, s.CallEnabled
		}
	}
	var buf strings.Builder
	if err := pyjson.SortedASCII(&buf, map[string]any{"policy": policy, "config": frozen}); err != nil {
		return TraceSnapshot{}, err
	}
	hash := sha256.Sum256([]byte(buf.String()))
	s.Revision = hex.EncodeToString(hash[:])
	return s, nil
}

type TraceAttempt struct {
	Agent, Node, Call, Parent string
	Attempt                   int32
}

// Invocation keys are stable across transport retries, and independent for
// each workflow validation attempt or delegated Agent call.
func (s TraceSnapshot) Open(a TraceAttempt, parent *TraceInvocation) (TraceInvocation, error) {
	if s.State != "collecting" && s.State != "ready" {
		return TraceInvocation{}, ErrTraceClosed
	}
	key, anchor := s.Source, s.Root
	if a.Node != "" {
		key = a.Node + ":" + strconv.Itoa(int(a.Attempt))
		anchor = TraceSpanID(a.Node)
	}
	if a.Call != "" {
		key = "agent-call:" + a.Call
	}
	ns, err := uuid.Parse(s.Ref.ID)
	if err != nil {
		return TraceInvocation{}, ErrTraceClosed
	}
	id := uuid.NewSHA1(ns, []byte(key)).String()
	if a.Parent != "" || a.Call != "" {
		if parent == nil || parent.ID != a.Parent || parent.ID == id || a.Call == "" {
			return TraceInvocation{}, ErrTraceParent
		}
		anchor = parent.Span
	}
	return TraceInvocation{ID: id, Agent: a.Agent, Node: a.Node, Attempt: a.Attempt, Call: a.Call,
		Span: TraceSpanID("agent-attempt:" + id), Parent: anchor}, nil
}

func (v TraceInvocation) Matches(prior TraceInvocation) bool {
	// A replay does not reopen a previously finalized invocation.
	v.Final, v.Span = prior.Final, prior.Span
	return v == prior
}
