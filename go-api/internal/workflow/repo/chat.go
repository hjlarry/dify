package repo

import (
	"context"
	"encoding/json"
	"math"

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
		Suffix: suffix, Status: status, Failure: failure, PromptTokens: int32(usage.Prompt), CompletionTokens: int32(usage.Completion), Elapsed: r.Elapsed, Metadata: string(metadata),
		PromptUnitPrice: string(usage.PromptUnitPrice), PromptPriceUnit: string(usage.PromptPriceUnit), CompletionUnitPrice: string(usage.CompletionUnitPrice), CompletionPriceUnit: string(usage.CompletionPriceUnit),
		Currency: usage.Currency, TotalPrice: string(usage.TotalPrice)}))
}
