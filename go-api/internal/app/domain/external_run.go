package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

var (
	ErrExternalPageClosed  = identity.Reject(409, "conflict", "The test page has left; use a new page session.")
	ErrExternalPageLimit   = identity.Reject(409, "conflict", "The test page file count or total byte limit is reached.")
	ErrExternalFileDefault = identity.Reject(400, "bad_request", "File-valued defaults are not supported, including nested files.")
	ErrExternalGone        = identity.Reject(410, "gone", "The temporary test result has expired.")
	ErrExternalTest        = identity.Reject(409, "conflict", "The external Agent is no longer available for this request.")
)

type ExternalRuntime interface {
	QueueExternalCall(context.Context, run.CallWork, *ExternalRun, string) error
	ReadyExternalDebug(context.Context) (*ExternalRun, string, error)
	EnterExternalNode(context.Context, ExternalNodeRequest) (*ExternalRun, error)
	StartExternal(context.Context, *ExternalRun) (*ExternalRun, error)
	ReadExternal(context.Context, Scope, string, string) (*ExternalRun, View, error)
	CancelExternal(context.Context, Scope, string, string, string, int) error
	ClaimExternal(context.Context, time.Time, time.Duration, bool, ExternalCapacity) (*ExternalCommand, error)
	FinishExternal(context.Context, *ExternalCommand) error
	RuntimeConnection(context.Context, Scope, string) (Connection, error)
}

type ExternalPolicy struct {
	Wait     *int   `json:"wait_seconds"`
	Timeout  string `json:"on_timeout"`
	Retries  int    `json:"additional_retries"`
	Interval int    `json:"retry_interval_seconds"`
}

func DefaultExternalPolicy() ExternalPolicy {
	n := 600
	return ExternalPolicy{Wait: &n, Timeout: "end_waiting", Retries: 1, Interval: 5}
}

func (p ExternalPolicy) Validate() error {
	if p.Wait != nil && (*p.Wait < 60 || *p.Wait > 3600) || p.Retries < 0 || p.Retries > 2 || p.Interval < 1 || p.Interval > 60 {
		return ErrExternalInput
	}
	switch p.Timeout {
	case "end_waiting", "request_cancellation", "cancel_and_retry":
		return nil
	}
	return ErrExternalInput
}

type ExternalTest struct {
	Page       string           `json:"page_session_id"`
	Generation int              `json:"expected_generation"`
	Key        string           `json:"idempotency_key"`
	Text       *string          `json:"task_text"`
	Leases     []string         `json:"input_lease_ids"`
	Outputs    []ExternalOutput `json:"outputs"`
	Policy     ExternalPolicy   `json:"policy"`
}

func ValidExternalPage(page string) bool {
	return page != "" && utf8.RuneCountInString(page) <= 128 && strings.IndexFunc(page, func(r rune) bool { return r < 33 }) < 0
}

// The persisted graph and its binding, not an editor-supplied revision,
// determine the agent, epoch, job and immutable connection on first use.
type ExternalNodeRequest struct {
	Run              *ExternalRun
	Workflow, WaitID string
	Job              ExternalJob
	Enabled          bool
}

type ExternalOwner struct {
	Tenant string  `json:"tenant_id"`
	Actor  string  `json:"initiator_id"`
	App    *string `json:"app_id"`
	Origin string  `json:"origin"`
	Role   string  `json:"actor_role"`
}

type ExecutionIdentity struct {
	ID           string `json:"execution_id"`
	Node         string `json:"node_id"`
	Frame        string `json:"frame_id"`
	WorkflowRun  string `json:"workflow_run_id,omitempty"`
	Conversation string `json:"conversation_id,omitempty"`
	Epoch        string `json:"binding_epoch"`
	Revision     string `json:"workflow_revision"`
}

// The tagged fields are also the shared 1.21.1 invocation snapshot. Keep wire
// response bodies and decrypted credentials outside this durable value.
type ExternalRun struct {
	ID               string            `json:"id"`
	Owner            ExternalOwner     `json:"scope"`
	Agent            string            `json:"agent_id"`
	Identity         ExecutionIdentity `json:"identity"`
	Message          string            `json:"message_id"`
	Parts            []map[string]any  `json:"parts"`
	Policy           ExternalPolicy    `json:"policy"`
	Fields           []ExternalOutput  `json:"declared_outputs"`
	Started          time.Time         `json:"started_at"`
	Logical          time.Time         `json:"logical_deadline"`
	Caller           string            `json:"caller_execution_id,omitempty"`
	Revision         string            `json:"connection_revision_id,omitempty"`
	Task             string            `json:"remote_task_id,omitempty"`
	Context          string            `json:"remote_context_id,omitempty"`
	Carried          string            `json:"carried_context_id,omitempty"`
	Remote           string            `json:"remote_state"`
	Submission       string            `json:"submission_state"`
	State            string            `json:"local_state"`
	Cancel           string            `json:"cancel_state"`
	Dispatched       *time.Time        `json:"dispatched_at"`
	Ended            *time.Time        `json:"ended_at"`
	WaitEnded        *time.Time        `json:"local_wait_ended_at"`
	Wait             *time.Time        `json:"wait_deadline"`
	CancelUntil      *time.Time        `json:"cancellation_deadline"`
	CancelTrigger    string            `json:"cancel_trigger,omitempty"`
	CancelStarted    bool              `json:"cancel_request_started"`
	CancelSent       bool              `json:"cancel_request_sent"`
	Track            *time.Time        `json:"tracking_deadline"`
	Outputs          map[string]any    `json:"outputs"`
	Error            string            `json:"error_code,omitempty"`
	Description      string            `json:"error_message,omitempty"`
	Issue            string            `json:"response_issue,omitempty"`
	Sequence         int               `json:"sequence"`
	RetryOf          string            `json:"retry_of,omitempty"`
	Queries          int               `json:"background_queries"`
	Blocked          bool              `json:"queries_blocked"`
	ObservationError string            `json:"observation_error_code,omitempty"`
	Asset            map[string]any    `json:"asset_snapshot"`
	Version          int               `json:"version"`
	Generation       *int              `json:"test_generation"`
	Tracing          bool              `json:"tracing_enabled"`
	Deleted          bool              `json:"deleted"`
	Job              map[string]any    `json:"job"`
}

func ExternalDigest(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

func ExternalID(prefix, key string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify:"+prefix+":"+key)).String()
}

func NewExternalTest(sc Scope, in ExternalTest, budget int) (*ExternalRun, error) {
	if !ValidExternalPage(in.Page) || in.Generation < 1 || in.Key == "" || utf8.RuneCountInString(in.Key) > 255 || in.Text == nil || len(*in.Text) > 1<<20 {
		return nil, ErrExternalInput
	}
	if err := in.Policy.Validate(); err != nil {
		return nil, err
	}
	defaults := in.Outputs == nil
	if defaults {
		in.Outputs = ExternalTextOutput()
	}
	if err := ValidateExternalOutputs(in.Outputs); err != nil {
		return nil, err
	}
	if in.Leases == nil {
		in.Leases = []string{}
	}
	seen := map[string]bool{}
	for _, id := range in.Leases {
		if uuid.Validate(id) != nil || seen[id] {
			return nil, ErrExternalInput
		}
		seen[id] = true
	}
	key := ExternalDigest(fmt.Sprintf("%s:%s:%s:%s:%d:%s", sc.Tenant, sc.Account, sc.Agent, in.Page, in.Generation, in.Key))
	now := time.Now().UTC().Truncate(time.Microsecond)
	return &ExternalRun{
		ID: ExternalID("external-test", key), Agent: sc.Agent, Message: ExternalID("external-test-message", key),
		Owner:    ExternalOwner{Tenant: sc.Tenant, Actor: sc.Account, Origin: "overview_test", Role: "account"},
		Identity: ExecutionIdentity{ID: key, Node: "overview-test", Frame: "root"},
		Parts:    []map[string]any{{"text": *in.Text}}, Fields: in.Outputs, Policy: in.Policy, Generation: &in.Generation,
		State: "waiting", Submission: "prepared", Cancel: "none", Remote: "unknown", Started: now, Logical: now.Add(time.Duration(budget) * time.Second),
		Job: map[string]any{"page_session_id": in.Page, "input_lease_ids": in.Leases, "overview_test_file_results": defaults},
	}, nil
}

func (v *ExternalRun) Scope() Scope {
	sc := Scope{Tenant: v.Owner.Tenant, Account: v.Owner.Actor, Agent: v.Agent}
	if v.Owner.App != nil {
		sc.App = *v.Owner.App
	}
	return sc
}

func (v *ExternalRun) Key() string {
	if v.Owner.Origin == "agent_call" {
		data, _ := json.Marshal([]string{"agent_call", v.ID})
		return ExternalDigest(string(data))
	}
	data, _ := json.Marshal([]any{v.Owner.App, v.Identity.ID, v.Identity.Frame, v.Sequence})
	return ExternalDigest(string(data))
}

func (v *ExternalRun) ExecutionKey() string {
	data, _ := json.Marshal([]string{v.Identity.ID, v.Identity.Frame})
	return ExternalDigest(string(data))
}

func (v *ExternalRun) SameRequest(next *ExternalRun) bool {
	if !reflect.DeepEqual(v.Owner, next.Owner) || v.Agent != next.Agent || v.Identity != next.Identity || !reflect.DeepEqual(v.Policy, next.Policy) || !reflect.DeepEqual(v.Generation, next.Generation) {
		return false
	}
	compare := func(r *ExternalRun) string {
		payload, _ := json.Marshal([]any{r.Parts, r.Fields, r.Job})
		return string(payload)
	}
	return compare(v) == compare(next)
}

func externalNullable(text string) any {
	if text == "" {
		return nil
	}
	return text
}

func (v *ExternalRun) Result(anchor string, stats View) View {
	metadata := View{"invocation_id": v.ID, "agent_id": v.Agent, "test_generation": v.Generation, "external_task_id": externalNullable(v.Task),
		"external_task_status": v.Remote, "submission_state": v.Submission, "cancellation_state": v.Cancel, "connection_revision_id": externalNullable(v.Revision),
		"sequence": v.Sequence, "asset_snapshot": v.Asset, "anchor_invocation_id": anchor}
	if v.Issue != "" {
		metadata["response_issue"] = map[string]any{"source": "external_agent_reply", "code": v.Issue}
	}
	return View{"invocation_id": v.ID, "state": v.State, "outputs": v.Outputs, "error_code": externalNullable(v.Error), "error_message": externalNullable(v.Description), "metadata": metadata, "statistics": stats}
}

func (v *ExternalRun) End(now time.Time, state, code, description string) {
	v.State, v.Error, v.Description = state, code, description
	v.Ended, v.WaitEnded = &now, &now
}

type ExternalCapacity struct{ WorkspaceConcurrency, EndpointConcurrency, QueryDefer, CancelWindow int }

type ExternalCommand struct {
	Run                *ExternalRun
	Supplement         string
	SupplementSequence int32
	ID, Lease, Kind    string
	Next               string
	Due                time.Time
	Background         bool
	Receipt            *ExternalReceipt
	TraceInputs        map[string]any
	Observations       []ExternalObservation
	Retry              *ExternalRun
	Files              []ExternalCallFile
}

type ExternalExchange struct {
	Operation, Message, Task, Context string
	AgentCall                         bool
	Parts                             []map[string]any
	Trace                             bool
}

type ExternalReceipt struct {
	Task, Context, State string
	// A confirmed terminal task may still contain unmappable output.
	OutputError   string
	Action        map[string]any
	CanSupplement bool
	Parts         []ExternalPart
	Trace         []ExternalCarrier
	Tokens        *int64
}

type ExternalWireError struct {
	Issue                string
	Code                 string
	Uncertain, Retryable bool
}

func (e *ExternalWireError) Error() string { return e.Code }
