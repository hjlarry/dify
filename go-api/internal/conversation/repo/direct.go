package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	apps "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// A continued conversation pins its original model configuration even after
// the app publishes a new one. A missing pin must never fall back to latest.
func (s Store) ModelConfig(ctx context.Context, t domain.Turn, pin string) (string, []byte, error) {
	if !t.Caller.Valid() || t.Mode != "agent" && !t.Fresh && uuid.Validate(pin) != nil || (t.Fresh || t.Mode == "agent") && pin != "" {
		return "", nil, domain.ErrConfig
	}
	row, err := sqlc.New(s.Pool).DirectModelConfig(ctx, sqlc.DirectModelConfigParams{Tenant: t.Tenant, App: t.App, Pinned: pin, Mode: t.Mode})
	if err != nil {
		if t.Mode == "agent" && errors.Is(err, pgx.ErrNoRows) {
			return "", []byte("{}"), nil
		}
		return "", nil, noRow(err, domain.ErrConfig)
	}
	var fields apps.View
	if json.Unmarshal(row.Config, &fields) != nil {
		return "", nil, domain.ErrConfig
	}
	decoded, err := apps.DecodeModelColumns(fields, true)
	if err != nil {
		return "", nil, domain.ErrConfig
	}
	raw, err := json.Marshal(decoded)
	return row.ID, raw, err
}

// AdmitDirect holds the application lock only across the concurrency and
// ownership checks and the initial inserts. No provider I/O takes place here.
func (s Store) AdmitDirect(ctx context.Context, t *domain.Turn, limit int) error {
	if !t.Caller.Valid() || t.Run != "" || t.Mode == "advanced-chat" || t.Mode != "agent" && uuid.Validate(t.ModelConfig) != nil {
		return domain.ErrInvalid
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		a, err := q.LockChatApp(ctx, sqlc.LockChatAppParams{Tenant: t.Tenant, App: t.App, ActorRole: t.Role, Actor: t.User, Mode: t.Mode})
		if err != nil {
			return noRow(err, domain.ErrConfig)
		}
		if t.Mode != "agent" {
			if t.Fresh && a.ModelConfig != t.ModelConfig {
				return domain.ErrChanged
			}
			if _, err = q.CheckDirectPin(ctx, sqlc.CheckDirectPinParams{Tenant: t.Tenant, App: t.App, Config: t.ModelConfig, Fresh: t.Fresh, Conversation: t.Conversation}); err != nil {
				return noRow(err, domain.ErrConfig)
			}
		}
		if err = q.ExpireMessageTasks(ctx, sqlc.ExpireMessageTasksParams{Tenant: t.Tenant, App: t.App}); err != nil {
			return err
		}
		if a.Concurrency > 0 && (limit <= 0 || int(a.Concurrency) < limit) {
			limit = int(a.Concurrency)
		}
		if limit > 0 {
			n, err := q.DirectCount(ctx, sqlc.DirectCountParams{Tenant: t.Tenant, App: t.App})
			if err != nil {
				return err
			}
			if n >= int64(limit) {
				return run.ErrActiveLimit
			}
		}
		if err = Begin(ctx, q, t); err != nil {
			return err
		}
		return q.CreateMessageTask(ctx, sqlc.CreateMessageTaskParams{Tenant: t.Tenant, App: t.App, Task: t.Task, MessageID: t.Message})
	})
}

// StopTask fences both the live message and its descendants by the same
// caller and origin. A no-op must not cancel calls on another surface.
func (s Store) StopTask(ctx context.Context, c domain.Caller, task string, closeCalls func(context.Context, pgx.Tx, run.Principal, string) error) error {
	if !c.Valid() || uuid.Validate(task) != nil {
		return domain.ErrInvalid
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		changed, err := sqlc.New(tx).StopMessageTask(ctx, sqlc.StopMessageTaskParams{Tenant: c.Tenant, App: c.App, ActorRole: c.Role, Actor: c.User, Task: task, Origin: c.Origin})
		if err != nil {
			return err
		}
		if changed == 0 {
			if c.Origin == "openapi" {
				return domain.ErrTask
			}
			return nil
		}
		if c.Mode == "agent" {
			return closeCalls(ctx, tx, c.Principal, task)
		}
		return nil
	})
}

func (s Store) TaskStopped(ctx context.Context, t domain.Turn, renew bool) (bool, error) {
	q := sqlc.New(s.Pool)
	var stopped bool
	var err error
	if renew {
		stopped, err = q.RenewMessageTask(ctx, sqlc.RenewMessageTaskParams{Tenant: t.Tenant, App: t.App, Task: t.Task, MessageID: t.Message, ActorRole: t.Role, Actor: t.User, Conversation: t.Conversation})
	} else {
		stopped, err = q.MessageStopping(ctx, sqlc.MessageStoppingParams{Tenant: t.Tenant, App: t.App, Task: t.Task, MessageID: t.Message})
	}
	return stopped, noRow(err, domain.ErrChanged)
}

// FinishDirect consumes the live task and writes the message in one commit.
// A previous owner cannot overwrite a stopped, expired or finalized message.
func (s Store) FinishDirect(ctx context.Context, t domain.Turn, result domain.DirectResult) (run.Reply, error) {
	var reply run.Reply
	if !t.Caller.Valid() {
		return reply, domain.ErrInvalid
	}
	raw, err := json.Marshal(result.Usage)
	if err != nil {
		return reply, err
	}
	u, err := provider.ReadUsage(raw)
	if err != nil {
		return reply, err
	}
	result.Usage = u
	prompts, err := json.Marshal(result.Prompts)
	if err != nil {
		return reply, err
	}
	var conflict error
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if x := result.Agent; x != nil {
			if e := settleAgent(ctx, q, t, x); e != nil {
				if !errors.Is(e, run.ErrAgentConflict) {
					return e
				}
				if result.Failure == "" {
					conflict = e
					result.Failure = "Conversation participant Binding is unavailable"
				}
			}
		}
		stopping, err := q.ConsumeMessageTask(ctx, sqlc.ConsumeMessageTaskParams{Tenant: t.Tenant, App: t.App, Task: t.Task, MessageID: t.Message})
		if err != nil {
			return noRow(err, domain.ErrChanged)
		}
		if t.Mode == "agent" && (stopping || result.Agent != nil && result.Agent.Requested) {
			if result.Metadata == nil {
				result.Metadata = map[string]any{}
			}
			result.Metadata["agent_stop_requested"] = true
			if result.Agent != nil && result.Agent.Outcome == "cancelled" {
				result.Metadata["agent_stop_confirmed"] = true
			}
		}
		if stopping {
			conflict = nil
			result.Failure = ""
		}
		reply, err = result.Reply(t)
		if err != nil {
			return err
		}
		n, err := q.FinishDirectMessage(ctx, sqlc.FinishDirectMessageParams{Tenant: t.Tenant, App: t.App, MessageID: t.Message, Conversation: t.Conversation, ActorRole: t.Role, Actor: t.User,
			Answer: reply.Answer, Prompt: string(prompts), Status: reply.Status, Failure: reply.Error, Metadata: string(reply.Metadata),
			PromptTokens: int32(u.Prompt), CompletionTokens: int32(u.Completion), Elapsed: u.Latency,
			PromptUnitPrice: string(u.PromptUnitPrice), PromptPriceUnit: string(u.PromptPriceUnit), CompletionUnitPrice: string(u.CompletionUnitPrice), CompletionPriceUnit: string(u.CompletionPriceUnit),
			Currency: u.Currency, TotalPrice: string(u.TotalPrice)})
		if err == nil && n != 1 {
			return domain.ErrConversation
		}
		return err
	})
	if err == nil {
		err = conflict
	}
	return reply, err
}
