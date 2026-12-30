package repo

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func traceSnapshot(r sqlc.ApplicationTraceRun) domain.TraceSnapshot {
	return domain.TraceSnapshot{
		Observed: r.UpdatedAt.Time,
		Ref:      domain.TraceRunRef{Tenant: r.TenantID.String(), App: r.AppID.String(), ID: r.ID.String()},
		Kind:     r.SourceKind, Source: r.SourceID.String(), Session: r.SessionID, TraceID: r.TraceID, Root: r.RootSpanID, State: r.State,
		Provider: r.Provider, Revision: r.ConfigRevision, Config: r.ProviderConfig, Content: r.CaptureContent, Agent: r.CaptureAgent,
		CallEnabled: r.CallCaptureEnabled != nil && *r.CallCaptureEnabled, CallContent: r.CallCaptureContent != nil && *r.CallCaptureContent,
	}
}

func (s *Store) FrozenTrace(ctx context.Context, o domain.TraceOrigin) (domain.TraceSnapshot, error) {
	r, err := sqlc.New(s.Pool).FrozenTrace(ctx, sqlc.FrozenTraceParams{Tenant: o.Tenant, App: o.App, Kind: o.Kind, Source: o.Source})
	if err != nil {
		return domain.TraceSnapshot{}, missing(err, domain.ErrTraceRunMissing)
	}
	return traceSnapshot(r), nil
}

// The unique source constraint arbitrates between a workflow start and its
// first concurrent Agent nodes. Never update a winning destination in place.
func (s *Store) FreezeTrace(ctx context.Context, o domain.TraceOrigin) (domain.TraceSnapshot, error) {
	existing, err := s.FrozenTrace(ctx, o)
	if !errors.Is(err, domain.ErrTraceRunMissing) {
		return existing, err
	}
	q := sqlc.New(s.Pool)
	rows, err := q.TraceSourceSettings(ctx, sqlc.TraceSourceSettingsParams{
		Tenant: o.Tenant, App: o.App, Kind: o.Kind, Source: o.Source, Workflow: o.Workflow,
	})
	if err != nil {
		return domain.TraceSnapshot{}, err
	}
	if len(rows) == 0 {
		return domain.TraceSnapshot{}, domain.ErrTraceSource
	}
	configs := map[string]json.RawMessage{}
	for _, row := range rows {
		configs[row.Provider] = row.TracingConfig
	}
	id, err := uuid.NewV7()
	if err != nil {
		return domain.TraceSnapshot{}, err
	}
	trace, err := uuid.NewV7()
	if err != nil {
		return domain.TraceSnapshot{}, err
	}
	snapshot, err := domain.FreezeTrace(o, id.String(), strings.ReplaceAll(trace.String(), "-", ""), rows[0].Policy, configs)
	if err != nil {
		return domain.TraceSnapshot{}, err
	}
	err = q.InsertTraceSnapshot(ctx, sqlc.InsertTraceSnapshotParams{
		Run: snapshot.Ref.ID, Tenant: o.Tenant, App: o.App, Kind: o.Kind, Source: o.Source,
		Provider: snapshot.Provider, Revision: snapshot.Revision, Config: snapshot.Config,
		TraceID: snapshot.TraceID, Root: snapshot.Root, SessionID: snapshot.Session,
		CaptureAgent: snapshot.Agent, CaptureContent: snapshot.Content, Calls: snapshot.CallEnabled, CallContent: snapshot.CallContent,
		State: snapshot.State, At: traceTime(time.Now()),
	})
	if err != nil {
		return domain.TraceSnapshot{}, err
	}
	return s.FrozenTrace(ctx, o)
}

func frozenInvocation(ctx context.Context, q *sqlc.Queries, run, id string) (domain.TraceInvocation, error) {
	v, err := q.FrozenInvocation(ctx, sqlc.FrozenInvocationParams{Run: run, Invocation: id})
	if err != nil {
		return domain.TraceInvocation{}, err
	}
	return domain.TraceInvocation{
		ID: v.ID.String(), Agent: v.AgentID.String(), Node: v.NodeExecutionID.String(), Attempt: v.Attempt,
		Call: v.AgentCallID.String(), Span: v.SpanID, Parent: v.ParentSpanID, Final: v.Finalized,
	}, nil
}

func (s *Store) OpenTraceInvocation(ctx context.Context, tenant, run string, a domain.TraceAttempt) (domain.TraceSnapshot, domain.TraceInvocation, error) {
	var snapshot domain.TraceSnapshot
	var invocation domain.TraceInvocation
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.LockTraceSnapshot(ctx, sqlc.LockTraceSnapshotParams{Tenant: tenant, Run: run})
		if err != nil {
			return missing(err, domain.ErrTraceRunMissing)
		}
		snapshot = traceSnapshot(row)
		if !snapshot.Agent {
			return nil
		}
		var parent *domain.TraceInvocation
		if a.Parent != "" {
			p, err := frozenInvocation(ctx, q, run, a.Parent)
			if err != nil {
				return missing(err, domain.ErrTraceParent)
			}
			parent = &p
		}
		next, err := snapshot.Open(a, parent)
		if err != nil {
			return err
		}
		current, err := frozenInvocation(ctx, q, run, next.ID)
		if err == nil {
			if !next.Matches(current) {
				return domain.ErrInvocationConflict
			}
			invocation = current
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		invocation = next
		return q.InsertTraceInvocation(ctx, sqlc.InsertTraceInvocationParams{
			Run: run, Invocation: next.ID, Agent: next.Agent, Node: next.Node, Attempt: next.Attempt,
			AgentCall: next.Call, Span: next.Span, Parent: next.Parent, At: traceTime(time.Now()),
		})
	})
	if err != nil {
		return domain.TraceSnapshot{}, domain.TraceInvocation{}, err
	}
	return snapshot, invocation, nil
}
