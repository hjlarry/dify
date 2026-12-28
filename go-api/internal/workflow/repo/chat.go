package repo

import (
	"context"
	"encoding/json"
	"math"

	"github.com/google/uuid"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Commit the visible answer and its accounting before publishing the
// terminal frame. A lost lease or a failed commit rolls both back.
func finishChatflow(ctx context.Context, q *sqlc.Queries, j domain.Job, end domain.Completion) error {
	o, r := j.Owner, end.Run
	suffix, err := q.ChatflowAnswerSuffix(ctx, sqlc.ChatflowAnswerSuffixParams{Tenant: o.Tenant, App: o.App, RunID: o.Run})
	if err != nil {
		return err
	}
	rows, err := q.ChatflowModelUsage(ctx, sqlc.ChatflowModelUsageParams{Tenant: o.Tenant, RunID: o.Run})
	if err != nil {
		return err
	}
	reasoning := map[string]string{}
	usage := provider.EmptyUsage()
	for _, row := range rows {
		if row.Reasoning != "" {
			reasoning[row.NodeID] += row.Reasoning
		}
		if u, err := provider.ReadUsage([]byte(row.Usage)); err == nil && u.Total > 0 {
			usage = usage.Plus(u)
		}
	}
	if min(end.PromptTokens, end.CompletionTokens) < 0 || max(end.PromptTokens, end.CompletionTokens) > math.MaxInt32 {
		return domain.ErrRunConflict
	}
	usage.Prompt, usage.Completion, usage.Total = end.PromptTokens, end.CompletionTokens, int64(r.Tokens)
	metadata, err := json.Marshal(map[string]any{"usage": usage, "reasoning": reasoning})
	if err != nil {
		return err
	}
	status, failure := "normal", ""
	switch r.Status {
	case "paused":
		status = "paused"
	case "failed":
		status, failure = "error", "Run failed: "+r.Error
	}
	return expectOne(q.FinishChatflowMessage(ctx, sqlc.FinishChatflowMessageParams{Tenant: o.Tenant, App: o.App, Actor: o.User, ActorRole: o.Role, Conversation: o.Conversation, MessageID: j.Message, RunID: o.Run,
		Suffix: suffix.Suffix, Replaced: suffix.Replaced, Status: status, Failure: failure, PromptTokens: int32(usage.Prompt), CompletionTokens: int32(usage.Completion), Elapsed: r.Elapsed, Metadata: string(metadata),
		PromptUnitPrice: string(usage.PromptUnitPrice), PromptPriceUnit: string(usage.PromptPriceUnit), CompletionUnitPrice: string(usage.CompletionUnitPrice), CompletionPriceUnit: string(usage.CompletionPriceUnit),
		Currency: usage.Currency, TotalPrice: string(usage.TotalPrice)}))
}

func chatReply(ctx context.Context, q *sqlc.Queries, p domain.Principal, id string) (domain.Reply, error) {
	row, err := q.ChatflowReply(ctx, sqlc.ChatflowReplyParams{Tenant: p.Tenant, App: p.App, RunID: id, Actor: p.User, ActorRole: p.Role})
	if err != nil {
		return domain.Reply{}, noRow(err, domain.ErrNoRun)
	}
	return domain.Reply{ID: row.ID, Conversation: row.Conversation, Answer: row.Answer, Created: row.CreatedAt.Time, Status: row.Status, Error: row.Failure, Metadata: json.RawMessage(row.Metadata)}, nil
}

func (s Runs) ChatReply(ctx context.Context, p domain.Principal, id string) (domain.Reply, error) {
	if !p.Valid() || uuid.Validate(id) != nil {
		return domain.Reply{}, domain.ErrNoRun
	}
	return chatReply(ctx, sqlc.New(s.Pool), p, id)
}

// The worker holds the run lease lock while recording all changes. Update
// only this metadata field so a resumed run can merge earlier citations.
func saveSources(ctx context.Context, q *sqlc.Queries, j domain.Job, sources []map[string]any) error {
	o := j.Owner
	reply, err := chatReply(ctx, q, o.Principal(), o.Run)
	if err != nil {
		return err
	}
	var meta struct {
		Sources []map[string]any `json:"retriever_resources"`
	}
	if reply.ID != j.Message || reply.Conversation != o.Conversation || json.Unmarshal(reply.Metadata, &meta) != nil {
		return domain.ErrRunConflict
	}
	raw, err := json.Marshal(domain.MergeSources(meta.Sources, sources))
	if err != nil {
		return err
	}
	return expectOne(q.SaveChatflowSources(ctx, sqlc.SaveChatflowSourcesParams{Tenant: o.Tenant, App: o.App, ActorRole: o.Role, Actor: o.User, Conversation: o.Conversation, MessageID: j.Message, RunID: o.Run, Sources: string(raw)}))
}

// currentChat combines the durable message at the last pause with the
// public event journal from this execution phase, in one database snapshot.
func currentChat(ctx context.Context, q *sqlc.Queries, p domain.Principal, id string, live bool) (domain.Reply, error) {
	message, err := chatReply(ctx, q, p, id)
	if err != nil || !live {
		return message, err
	}
	suffix, err := q.ChatflowAnswerSuffix(ctx, sqlc.ChatflowAnswerSuffixParams{Tenant: p.Tenant, App: p.App, RunID: id})
	if err != nil {
		return domain.Reply{}, err
	}
	if suffix.Replaced {
		message.Answer = ""
	}
	message.Answer += suffix.Suffix
	return message, nil
}
