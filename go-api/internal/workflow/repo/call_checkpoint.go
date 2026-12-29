package repo

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (c lockedCall) checkpointWork(event domain.AgentEvent) (domain.CallWork, error) {
	w, err := c.work()
	if err != nil {
		return w, err
	}
	if !event.Terminal() || event.Run == "" || event.Run != w.Record.Execution || len(event.Fingerprint) != 64 {
		return w, domain.ErrCallCheckpoint
	}
	if _, err = hex.DecodeString(event.Fingerprint); err != nil {
		return w, domain.ErrCallCheckpoint
	}
	return w, nil
}

// The snapshot and redacted target message are a single checkpoint. A lost
// response is accepted only for the same association and terminal identity.
func (s Runs) CheckpointChild(ctx context.Context, d domain.CallPermit, event domain.AgentEvent) error {
	return s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		w, err := c.checkpointWork(event)
		if err != nil {
			return err
		}
		if w.Record.Target.Kind != "dify" {
			return domain.ErrCallOperation
		}
		if !c.ownsContext() {
			return nil
		}
		p := w.Parent
		binding, err := q.LockChildCheckpoint(ctx, sqlc.LockChildCheckpointParams{Tenant: p.Tenant, Root: p.Root, ActorRole: p.Role, Actor: p.User, Agent: w.Record.Target.ID, Pin: w.Record.Snapshot, ContextID: w.Record.Context})
		if err != nil {
			return noRow(err, domain.ErrCallCheckpoint)
		}
		receipt := domain.NativeReceipt{Association: w.Association(), Fingerprint: event.Fingerprint}
		previous, err := q.ChildAgentReceipt(ctx, sqlc.ChildAgentReceiptParams{App: binding.App, CallID: w.ID, ContextID: w.Record.Context, Actor: p.User, ActorRole: p.Role})
		if err == nil {
			var old domain.NativeReceipt
			if json.Unmarshal([]byte(previous), &old) != nil || old != receipt {
				return domain.ErrCallCheckpoint
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if snapshot := event.Data["session_snapshot"]; snapshot != nil {
			if binding.Active {
				if err = saveChildBinding(ctx, q, p.Tenant, binding.App, binding.Participant, snapshot); err != nil {
					return err
				}
			} else if !binding.Retired || !p.Closed {
				return domain.ErrCallCheckpoint
			}
		}
		meta, err := json.Marshal(receipt)
		if err != nil {
			return err
		}
		input, err := w.InputValue()
		if err != nil {
			return err
		}
		msg := sqlc.SaveChildMessageParams{App: binding.App, ContextID: w.Record.Context, CallID: w.ID, Metadata: string(meta), Task: domain.CallTask(domain.CallLogValue(input)), Status: "error"}
		switch event.Type {
		case "run_succeeded":
			msg.Status = "normal"
			msg.Answer = domain.CallTask(domain.CallLogValue(event.Data["output"]))
		case "run_failed":
			msg.Failure = "native_run_failed"
		case "run_cancelled":
			msg.Failure = "native_run_stopped"
		}
		return expectOne(q.SaveChildMessage(ctx, msg))
	})
}

func saveChildBinding(ctx context.Context, q *sqlc.Queries, tenant, app, id string, snapshot any) error {
	if _, ok := snapshot.(map[string]any); !ok {
		return domain.ErrCallCheckpoint
	}
	b, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	return expectOne(q.SaveChildBinding(ctx, sqlc.SaveChildBindingParams{Tenant: tenant, App: app, Participant: id, Snapshot: string(b)}))
}

// A terminal usage observation is not a second model debit. Keep the first
// report per execution, with no price when the backend supplied only counts.
func (s Runs) RecordChildUsage(ctx context.Context, d domain.CallPermit, event domain.AgentEvent) error {
	if !event.Terminal() || event.Data["usage"] == nil {
		return nil
	}
	id, err := uuid.Parse(event.Run)
	if err != nil {
		return domain.ErrCallUUID
	}
	raw, err := json.Marshal(event.Data["usage"])
	if err != nil {
		return err
	}
	usage, err := provider.ReadUsage(raw)
	if err != nil {
		return err
	}
	v := sqlc.SaveChildUsageParams{Tenant: d.Parent.Tenant, Launch: d.Parent.ID, CallID: d.ID, Token: d.Token, Native: event.Run, Execution: id.String(), Prompt: usage.Prompt, Completion: usage.Completion, TotalTokens: usage.Total}
	if usage.Currency != "" && utf8.RuneCountInString(usage.Currency) <= 16 && (usage.TotalPrice != "0.0" || usage.PromptUnitPrice != "0.0" || usage.CompletionUnitPrice != "0.0") {
		v.Cost, v.Currency = string(usage.TotalPrice), usage.Currency
	}
	return sqlc.New(s.Pool).SaveChildUsage(ctx, v)
}

func (s Runs) NestedLaunch(ctx context.Context, d domain.CallPermit, run string) (*domain.CallLaunch, error) {
	id, err := uuid.Parse(run)
	if err != nil {
		return nil, domain.ErrCallUUID
	}
	row, err := sqlc.New(s.Pool).BoundAgentCallRun(ctx, sqlc.BoundAgentCallRunParams{Launch: d.ID, Native: id.String()})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p, err := callParent(row)
	if err != nil || p.Call != d.ID || p.Tenant != d.Parent.Tenant || p.Root != d.Parent.Root || p.User != d.Parent.User || p.Role != d.Parent.Role {
		return nil, domain.ErrCallUnavailable
	}
	return &domain.CallLaunch{Parent: p, Native: run}, nil
}
