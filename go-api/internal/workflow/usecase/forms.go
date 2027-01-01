package usecase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type FormStore interface {
	SaveTestForm(context.Context, domain.Principal, domain.Version, domain.FormRecord, domain.Delivery) error
	ClaimMail(context.Context, time.Duration) (domain.FormMail, bool, error)
	SettleMail(context.Context, domain.FormMail, bool) error
	Membership
	Suspend(context.Context, domain.Job, domain.Suspension, domain.Completion) error
	LoadPause(context.Context, domain.Job) (domain.Pause, error)
	ExecutionForm(context.Context, domain.RunOwner, string, string) (domain.FormRecord, error)
	FormByToken(context.Context, string) (domain.FormRecord, domain.Recipient, error)
	SubmitForm(context.Context, domain.Submission, time.Duration) error
	ExpireForms(context.Context, time.Duration) (bool, error)
	WakeExternal(context.Context) (bool, error)
}

type Forms struct {
	Mail    Mailer
	WebURL  string
	Store   FormStore
	Objects blob.Store
	Vault   provider.Vault
	Global  time.Duration
}

func (s Forms) Timeout() time.Duration {
	if s.Global <= 0 {
		return 7 * 24 * time.Hour
	}
	return s.Global
}
func (s Forms) Expire(ctx context.Context) (bool, error) {
	return s.Store.ExpireForms(ctx, s.Timeout())
}

// Form state belongs to one worker attempt. Multiple branches can reach a
// human node concurrently, before the dispatcher decides whether to pause.
type RunForms struct {
	service Forms
	job     domain.Job
	mu      sync.Mutex
	items   map[string]domain.PendingForm
}

func (s Forms) Bind(j domain.Job) *RunForms {
	return &RunForms{service: s, job: j, items: map[string]domain.PendingForm{}}
}

func (r *RunForms) Resolve(ctx context.Context, in engine.Invocation) (nodes.Form, error) {
	j := r.job
	o := j.Owner
	if in.RunID != o.Run || uuid.Validate(in.ID) != nil {
		return nodes.Form{}, domain.ErrNoForm
	}
	var item domain.PendingForm
	if in.SessionID != "" {
		f, err := r.service.Store.ExecutionForm(ctx, o, in.ID, in.Node.ID)
		if err != nil {
			return nodes.Form{}, err
		}
		item.Record = f
	} else {
		now := time.Now().UTC()
		d, expires, err := nodes.RenderForm(in, now)
		if err != nil {
			return nodes.Form{}, err
		}
		deliveries, display, err := buildDeliveries(ctx, r.service.Store, j, in, "")
		if err != nil {
			return nodes.Form{}, err
		}
		d.Display = display
		item.Deliveries = deliveries
		item.Record = domain.FormRecord{ID: in.ID, Tenant: o.Tenant, App: o.App, Run: o.Run, Conversation: o.Conversation, Node: in.Node.ID, Status: "waiting", Created: now, Expires: expires, Definition: d}
		for _, delivery := range deliveries {
			item.Record.Recipients = append(item.Record.Recipients, delivery.Recipients...)
		}
	}
	r.mu.Lock()
	r.items[in.ID] = item
	r.mu.Unlock()
	return nodes.RestoreForm(item.Record)
}
func (r *RunForms) item(id string) (domain.PendingForm, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	item, ok := r.items[id]
	return item, ok
}

const protectedPausePrefix = "workflow-pauses/go-v1/"

func objectKey(o domain.RunOwner, id string) string {
	return protectedPausePrefix + o.Tenant + "/" + o.Run + "/" + id
}

func (s Forms) Load(ctx context.Context, j domain.Job, p Program) ([]byte, error) {
	row, err := s.Store.LoadPause(ctx, j)
	if err != nil {
		return nil, err
	}
	if s.Objects == nil || p.Forms == nil || !row.Valid(j.Owner) || row.ID != j.PauseID {
		return nil, domain.ErrPause
	}
	protected := strings.HasPrefix(row.Key, protectedPausePrefix)
	if protected && row.Key != objectKey(j.Owner, row.ID) {
		return nil, domain.ErrPause
	}
	data, err := s.Objects.Read(ctx, row.Key, 192<<20)
	if err != nil {
		return nil, err
	}
	if protected {
		data, err = restore(ctx, s.Vault, j.Owner, data)
		if err != nil {
			return nil, err
		}
	} else {
		hash := sha256.Sum256(data)
		if !bytes.Equal(j.LegacyDigest, hash[:]) {
			return nil, domain.ErrPause
		}
		var legacy struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(data, &legacy) != nil || legacy.Version != "1" {
			return nil, domain.ErrPause
		}
	}
	resume, err := DecodePauseWithSources(j.Owner, row, p.Plan, data, p.Sources)
	if err != nil {
		return nil, err
	}
	return resume.Checkpoint, nil
}

func (s Forms) Pause(ctx context.Context, j domain.Job, p Program, out engine.Outcome, end domain.Completion) error {
	if s.Objects == nil || p.Forms == nil || len(out.Reasons) == 0 {
		return domain.ErrPause
	}
	id := uuid.NewString()
	o := j.Owner
	row := domain.Pause{ID: id, Run: o.Run, Workflow: o.Workflow, Key: objectKey(o, id)}
	pending := domain.Suspension{Pause: row}
	for _, reason := range out.Reasons {
		if reason.Type == "external_wait" && reason.WaitType == domain.ExternalAgentWait {
			if uuid.Validate(reason.SessionID) != nil || uuid.Validate(reason.InvocationID) != nil || reason.FrameID == "" || reason.NodeID == "" {
				return domain.ErrPause
			}
			pending.Waits = append(pending.Waits, domain.ExternalWait{ID: reason.SessionID, Node: reason.NodeID, Title: reason.Title, Execution: reason.InvocationID, Frame: reason.FrameID})
			continue
		}
		item, ok := p.Forms.item(reason.SessionID)
		if !ok || reason.Type != "hitl_required" || reason.SessionID != reason.InvocationID || reason.NodeID != item.Record.Node {
			return domain.ErrPause
		}
		pending.Forms = append(pending.Forms, item)
	}
	events, err := PauseFrames(j, end.Run, pending.Forms, pending.Waits...)
	if err != nil {
		return err
	}
	end.Events = append(end.Events, events...)
	data, err := EncodePause(o, row, p.Plan, ResumeData{Checkpoint: out.Checkpoint})
	if err != nil {
		return err
	}
	protected, err := protect(ctx, s.Vault, o, data)
	if err != nil {
		return err
	}
	if err = blob.SaveGenerated(ctx, s.Objects, row.Key, protected); err != nil {
		return err
	}
	if err = s.Store.Suspend(ctx, j, pending, end); err != nil {
		// If commit acknowledgement was lost, the published key can still be
		// live. Remove only when a rejected transaction is certain.
		if errors.Is(err, domain.ErrStopped) || errors.Is(err, domain.ErrLease) || errors.Is(err, domain.ErrPause) {
			_ = s.Objects.Remove(ctx, row.Key)
		}
		return err
	}
	s.release(ctx, j)
	return nil
}

func (s *Forms) release(ctx context.Context, j domain.Job) {
	if s != nil && s.Objects != nil && uuid.Validate(j.PauseID) == nil {
		_ = s.Objects.Remove(ctx, objectKey(j.Owner, j.PauseID))
	}
}

func PauseFrames(j domain.Job, run domain.Run, forms []domain.PendingForm, waits ...domain.ExternalWait) ([]domain.StreamEvent, error) {
	var c domain.Change
	var reasons []engine.Fields
	var paused []string
	for _, item := range forms {
		f := item.Record
		def := f.Definition
		token, channels := f.Disposition(j.Origin == "debugger" || j.Origin == "explore")
		if j.Origin == "trigger" {
			token, channels = "", []string{}
		}
		reason := engine.Fields{"TYPE": "human_input_required", "form_version": "1", "form_id": f.ID, "node_id": f.Node, "node_title": def.Title, "form_content": def.Rendered,
			"inputs": def.Inputs, "actions": def.Actions, "form_token": optional(token), "approval_channels": channels, "expiration_time": f.Expires.Unix(), "resolved_default_values": def.Defaults}
		data := maps.Clone(reason)
		delete(data, "TYPE")
		data["display_in_ui"] = def.Display
		if err := emitFrame(&c, j, "human_input_required", data); err != nil {
			return nil, err
		}
		reasons = append(reasons, reason)
		paused = append(paused, f.Node)
	}
	for _, w := range waits {
		reasons = append(reasons, engine.Fields{"TYPE": "external_wait", "wait_type": domain.ExternalAgentWait, "wait_id": w.ID,
			"node_id": w.Node, "node_title": w.Title, "node_execution_id": w.Execution, "execution_id": w.Execution, "frame_id": w.Frame})
		paused = append(paused, w.Node)
	}
	outputs := run.Outputs
	if len(outputs) == 0 || string(outputs) == "null" {
		outputs = json.RawMessage("{}")
	}
	err := emitFrame(&c, j, "workflow_paused", engine.Fields{"workflow_run_id": j.Owner.Run, "paused_nodes": paused, "reasons": reasons, "status": "paused", "outputs": outputs,
		"created_at": run.Created.Unix(), "elapsed_time": run.Elapsed, "total_tokens": run.Tokens, "total_steps": run.Steps})
	return c.Events, err
}

func (r *RunForms) completed(c *domain.Change, e engine.Event) error {
	event, ok := nodes.FormCompletion(e)
	if !ok || r == nil {
		return nil
	}
	item, ok := r.item(e.InvocationID)
	if !ok {
		return domain.ErrNoForm
	}
	data := engine.Fields{"form_id": e.InvocationID, "node_id": e.NodeID, "node_title": item.Record.Definition.Title}
	if event.Kind == nodes.FormTimeout {
		data["expiration_time"] = item.Record.Expires.Unix()
		return emitFrame(c, r.job, "human_input_form_timeout", data)
	}
	values := publicFields(e.Result.Outputs)
	data["rendered_content"], data["action_id"], data["action_text"] = values["__rendered_content"], values["__action_id"], values["__action_value"]
	data["submitted_data"] = publicFields(e.Result.Inputs)
	return emitFrame(c, r.job, "human_input_form_filled", data)
}

func (s Forms) Active(ctx context.Context, p domain.Principal, origin, token string) (domain.FormRecord, domain.Recipient, error) {
	f, r, err := s.Store.FormByToken(ctx, token)
	if err != nil {
		return domain.FormRecord{}, domain.Recipient{}, err
	}
	if p.App == "" && origin == "debugger" && p.Role == "account" {
		p.App = f.App
	}
	allowed := false
	if p.Tenant == f.Tenant && p.App == f.App {
		switch origin {
		case "service-api", "web-app", "openapi":
			allowed = r.Kind == "standalone_web_app"
			if !allowed && origin == "openapi" {
				return domain.FormRecord{}, domain.Recipient{}, domain.ErrFormSurface
			}
		case "debugger", "explore":
			allowed = p.Role == "account" && p.Valid() && (r.Kind == "backstage" || r.Kind == "console")
			if r.Kind == "console" {
				var payload struct {
					Account string `json:"account_id"`
				}
				allowed = allowed && json.Unmarshal(r.Payload, &payload) == nil && payload.Account == p.User
			}
		}
	}
	if !allowed {
		return domain.FormRecord{}, domain.Recipient{}, domain.ErrNoForm
	}
	if err = f.Active(time.Now(), s.Timeout()); err != nil {
		return f, r, err
	}
	return f, r, nil
}

func (s Forms) Submit(ctx context.Context, p domain.Principal, origin, token, action string, data engine.Fields, files func(domain.Principal) nodes.InputFileResolver) (domain.FormRecord, error) {
	f, r, err := s.Active(ctx, p, origin, token)
	if err != nil {
		return f, err
	}
	p.App = f.App
	if !p.Valid() {
		return domain.FormRecord{}, domain.ErrNoForm
	}
	body, err := nodes.NormalizeSubmission(ctx, f.Definition, action, data, origin == "service-api", files(p))
	if err != nil {
		return f, err
	}
	sub := domain.Submission{Tenant: p.Tenant, App: p.App, Run: f.Run, Form: f.ID, Recipient: r.ID, Action: action, Token: token, Data: body}
	if p.Role == "account" {
		sub.Account = p.User
	} else {
		sub.EndUser = p.User
	}
	return f, s.Store.SubmitForm(ctx, sub, s.Timeout())
}

// ActiveLink authenticates the recipient directly, even in a browser without
// a WebApp passport. Console-only previews require their account middleware.
func (s Forms) ActiveLink(ctx context.Context, token string) (domain.FormRecord, domain.Recipient, error) {
	f, r, err := s.Store.FormByToken(ctx, token)
	if err != nil {
		return f, r, err
	}
	switch r.Kind {
	case "standalone_web_app", "email_member", "email_external", "backstage":
	default:
		return domain.FormRecord{}, domain.Recipient{}, domain.ErrNoForm
	}
	return f, r, f.Active(time.Now(), s.Timeout())
}

func (s Forms) SubmitLink(ctx context.Context, token, action string, data engine.Fields, files func(domain.FormRecord, domain.Recipient) nodes.InputFileResolver) (domain.FormRecord, error) {
	f, r, err := s.ActiveLink(ctx, token)
	if err != nil {
		return f, err
	}
	body, err := nodes.NormalizeSubmission(ctx, f.Definition, action, data, false, files(f, r))
	if err != nil {
		return f, err
	}
	// Only the recipient is known. A bearer link never attributes the action
	// to the initiating user or to the account that designed this form.
	return f, s.Store.SubmitForm(ctx, domain.Submission{Tenant: f.Tenant, App: f.App, Run: f.Run, Form: f.ID, Recipient: r.ID, Action: action, Token: token, Data: body}, s.Timeout())
}

func FormDefinition(f domain.FormRecord) engine.Fields {
	d := f.Definition
	defaults := map[string]string{}
	for k, raw := range d.Defaults {
		v, err := engine.NewValue(raw)
		if err != nil || raw == nil {
			defaults[k] = ""
			continue
		}
		switch raw.(type) {
		case []any, engine.Fields:
			defaults[k] = v.Text()
		default:
			defaults[k] = v.Diagnostic()
		}
	}
	return engine.Fields{"form_content": d.Rendered, "inputs": d.Inputs, "resolved_default_values": defaults, "user_actions": d.Actions, "expiration_time": f.Expires.Unix()}
}
