package repo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func callParent(r sqlc.AgentCallParentRun) (domain.CallParent, error) {
	p := domain.CallParent{
		ID: r.ID.String(), Root: r.RootRunID.String(), Agent: r.ParentAgentID.String(), Surface: r.Surface,
		Principal:    domain.Principal{Tenant: r.TenantID.String(), App: r.AppID.String(), User: r.PrincipalID.String(), Role: strings.ReplaceAll(r.PrincipalKind, "_", "-")},
		Conversation: r.ConversationID.String(), WorkflowRun: r.WorkflowRunID.String(), Execution: r.ParentNodeExecutionID.String(),
		Call: r.ParentCallID.String(), Task: r.AppTaskID.String(), Message: r.SourceMessageID.String(), Deadline: r.DeadlineAt.Time,
		Native: r.NativeRunID.String(), Closed: r.ClosedAt.Valid, Sealed: r.OutputSealedAt.Valid,
	}
	d := json.NewDecoder(bytes.NewReader(r.Config))
	d.DisallowUnknownFields()
	d.UseNumber()
	if d.Decode(&p.Config) != nil || !p.Valid() {
		return domain.CallParent{}, domain.ErrCallUnavailable
	}
	return p, nil
}

func lockParent(ctx context.Context, q *sqlc.Queries, id string) (domain.CallParent, error) {
	r, err := q.LockAgentParent(ctx, id)
	if err != nil {
		return domain.CallParent{}, noRow(err, domain.ErrCallUnavailable)
	}
	return callParent(r)
}

// Store registration and replay checks under the same lock. Neither a
// duplicate admission nor a race with a Workflow stop extends the deadline.
func (s Runs) RegisterCallParent(ctx context.Context, p domain.CallParent, timeout time.Duration) (domain.CallParent, error) {
	if !p.Valid() || p.Call != "" || timeout <= 0 {
		return domain.CallParent{}, domain.ErrCallUnavailable
	}
	var result domain.CallParent
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		now := time.Now().UTC()
		p.Deadline = now.Add(timeout)
		if p.Surface == "agent_app" && p.Message != "" {
			if err := q.LockCallConversation(ctx, p.Conversation); err != nil {
				return err
			}
			if _, err := q.LockAgentCallMessage(ctx, sqlc.LockAgentCallMessageParams{Tenant: p.Tenant, App: p.App, Conversation: p.Conversation, Task: p.Task, MessageID: p.Message}); err != nil {
				return noRow(err, domain.ErrCallInactive)
			}
		}
		if p.WorkflowRun != "" {
			row, err := q.LockAgentCallWorkflow(ctx, sqlc.LockAgentCallWorkflowParams{Tenant: p.Tenant, App: p.App, RunID: p.WorkflowRun})
			if err != nil {
				return noRow(err, domain.ErrCallUnavailable)
			}
			if !row.Active {
				return domain.ErrCallUnavailable
			}
			// A long human-input pause can exhaust the original execution window.
			if original := row.CreatedAt.Time.Add(timeout); original.After(now) {
				p.Deadline = original
			}
		}
		var err error
		result, err = registerCallParent(ctx, q, p)
		return err
	})
	if err != nil {
		return domain.CallParent{}, err
	}
	return result, nil
}

func registerCallParent(ctx context.Context, q *sqlc.Queries, p domain.CallParent) (domain.CallParent, error) {
	config, err := json.Marshal(p.Config)
	if err != nil {
		return domain.CallParent{}, domain.ErrCallUnavailable
	}
	err = q.RegisterAgentParent(ctx, sqlc.RegisterAgentParentParams{Launch: p.ID, Tenant: p.Tenant, App: p.App, Root: p.Root, Agent: p.Agent, ActorRole: p.StoredRole(), Actor: p.User, Surface: p.Surface, Deadline: timestamp(p.Deadline),
		Conversation: p.Conversation, Workflow: p.WorkflowRun, Execution: p.Execution, ParentCall: p.Call, Config: config, Task: p.Task, Message: p.Message})
	if err != nil {
		return domain.CallParent{}, err
	}
	got, err := lockParent(ctx, q, p.ID)
	if err != nil {
		return domain.CallParent{}, err
	}
	p.Native, p.Deadline = got.Native, got.Deadline
	if !got.Deadline.After(time.Now()) || got.Closed || got.Sealed || !reflect.DeepEqual(p, got) {
		return domain.CallParent{}, domain.ErrCallUnavailable
	}
	return got, nil
}

func (s Runs) BindCallRun(ctx context.Context, launch, native string) (domain.CallParent, error) {
	id, err := uuid.Parse(native)
	if err != nil || uuid.Validate(launch) != nil {
		return domain.CallParent{}, domain.ErrCallUnavailable
	}
	q := sqlc.New(s.Pool)
	r, err := q.BoundAgentCallRun(ctx, sqlc.BoundAgentCallRunParams{Launch: launch, Native: id.String()})
	if errors.Is(err, pgx.ErrNoRows) {
		r, err = q.BindAgentCallRun(ctx, sqlc.BindAgentCallRunParams{Launch: launch, Native: id.String()})
	}
	if err != nil {
		var pg *pgconn.PgError
		if errors.Is(err, pgx.ErrNoRows) || errors.As(err, &pg) && pg.Code == "23505" {
			return domain.CallParent{}, domain.ErrCallUnavailable
		}
		return domain.CallParent{}, err
	}
	return callParent(r)
}

// RegisterChildParent derives all inherited authority from a live dispatch.
// Cross-app delegation changes only the app and agent, never the actor.
func (s Runs) RegisterChildParent(ctx context.Context, d domain.CallPermit, app string, config domain.CallConfig) (domain.CallParent, error) {
	var out domain.CallParent
	err := s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		r := c.row
		if !c.feedable(time.Now()) || r.Status != "running" && r.Status != "dispatching" {
			return domain.ErrCallInactive
		}
		if r.TargetKind != "dify" || optionalValue(r.SnapshotID) != config.Snapshot {
			return domain.ErrCallPin
		}
		p := domain.CallParent{
			Principal: c.parent.Principal, ID: d.ID, Call: d.ID, Root: c.parent.Root,
			Agent: r.TargetID.String(), Conversation: r.ContextID.String(), Surface: "agent_app", Deadline: c.deadline(), Config: config,
		}
		p.App = app
		if !p.Valid() {
			return domain.ErrCallUnavailable
		}
		var err error
		out, err = registerCallParent(ctx, q, p)
		return err
	})
	return out, err
}

func (s Runs) OriginalCallPlan(ctx context.Context, p domain.CallParent, pin string) (domain.TemporaryPlan, error) {
	return originalCallPlan(ctx, sqlc.New(s.Pool), p, pin)
}

func originalCallPlan(ctx context.Context, q *sqlc.Queries, p domain.CallParent, pin string) (domain.TemporaryPlan, error) {
	var empty domain.TemporaryPlan
	if !p.Valid() || !p.Config.Temporary || !domain.CallUUID(pin) {
		return empty, domain.ErrCallCapture
	}
	row, err := q.OriginalCallPlan(ctx, sqlc.OriginalCallPlanParams{
		Launch: p.ID, Tenant: p.Tenant, Root: p.Root, Pin: pin, App: p.App, Actor: p.User, ActorRole: p.StoredRole(), Agent: p.Agent,
	})
	if err != nil {
		return empty, noRow(err, domain.ErrCallCapture)
	}
	prior, err := callParent(row)
	if err != nil || !prior.Config.Temporary || prior.Config.Capture == nil {
		return empty, domain.ErrCallCapture
	}
	return *prior.Config.Capture, nil
}
