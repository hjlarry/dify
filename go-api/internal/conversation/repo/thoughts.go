package repo

import (
	"context"
	"encoding/json"
	"math"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// SaveThought locks the active message task in the write statement. A
// cancelled or superseded execution cannot publish a later observation.
func (s Store) SaveThought(ctx context.Context, t domain.Turn, v *domain.Thought) error {
	if !t.Caller.Valid() || t.Mode != "agent" && t.Mode != "agent-chat" || v.Message != t.Message || uuid.Validate(v.ID) != nil || v.Position < 1 || v.Position > math.MaxInt32 {
		return domain.ErrInvalid
	}
	if v.Labels == nil {
		v.Labels = provider.Object{}
	}
	if v.Meta == nil {
		v.Meta = provider.Object{}
	}
	if v.Files == nil {
		v.Files = []string{}
	}
	files := ""
	if len(v.Files) > 0 {
		b, err := json.Marshal(v.Files)
		if err != nil {
			return err
		}
		files = string(b)
	}
	labels, err := json.Marshal(v.Labels)
	if err != nil {
		return err
	}
	meta, err := json.Marshal(v.Meta)
	if err != nil {
		return err
	}
	u := v.Usage
	if u == (provider.Usage{}) {
		u = provider.EmptyUsage()
		u.PromptPriceUnit, u.CompletionPriceUnit = "0.001", "0.001"
	}
	raw, err := json.Marshal(u)
	if err != nil {
		return err
	}
	if u, err = provider.ReadUsage(raw); err != nil {
		return err
	}
	creator := t.StoredRole()
	// The classic runner uses account for both origins. V2 stores the actual role.
	if t.Mode == "agent-chat" {
		creator = "account"
	}
	stamp, err := sqlc.New(s.Pool).SaveAgentThought(ctx, sqlc.SaveAgentThoughtParams{
		Tenant: t.Tenant, App: t.App, ActorRole: t.Role, Actor: t.User, Mode: t.Mode, Conversation: t.Conversation, Task: t.Task, MessageID: t.Message,
		ThoughtID: v.ID, Ordinal: int32(v.Position), Thought: v.Text, Answer: v.Answer, Tool: v.Tool, Input: v.Input, Observation: v.Observation, Process: v.Process, Files: files, Labels: string(labels), Meta: string(meta), Creator: creator,
		PromptTokens: int32(u.Prompt), PromptUnit: string(u.PromptUnitPrice), PromptPriceUnit: string(u.PromptPriceUnit), CompletionTokens: int32(u.Completion), CompletionUnit: string(u.CompletionUnitPrice), CompletionPriceUnit: string(u.CompletionPriceUnit),
		Tokens: int32(u.Total), Price: string(u.TotalPrice), Currency: u.Currency, Latency: u.Latency,
	})
	if err != nil {
		return noRow(err, domain.ErrChanged)
	}
	v.Created = stamp.Time
	return nil
}

func stringValue(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func storedThought(r sqlc.MessagePageThoughtsRow) domain.Thought {
	v := domain.Thought{ID: r.ID, Message: r.MessageID, Position: int(r.Position), Created: r.CreatedAt.Time, Text: stringValue(r.Thought), Answer: stringValue(r.Answer), Tool: stringValue(r.Tool), Input: stringValue(r.ToolInput), Observation: stringValue(r.Observation), Process: r.Process}
	if json.Unmarshal([]byte(r.ToolMetaStr), &v.Meta) != nil {
		v.Meta = nil
	}
	if json.Unmarshal([]byte(r.Files), &v.Files) != nil {
		v.Files = nil
	}
	return v
}

func (l AgentExchange) Thought(i int) domain.Thought {
	row := l.Thoughts[i]
	v := storedThought(row)
	if json.Unmarshal([]byte(row.ToolLabelsStr), &v.Labels) != nil {
		v.Labels = nil
	}
	return v
}

// Thoughts loads only turns selected by the branch-aware history reader.
func (s Store) Thoughts(ctx context.Context, t domain.Turn, ids []string) (map[string][]domain.Thought, error) {
	if !t.Caller.Valid() || t.Mode != "agent" && t.Mode != "agent-chat" {
		return nil, domain.ErrInvalid
	}
	result := map[string][]domain.Thought{}
	if len(ids) == 0 {
		return result, nil
	}
	rows, err := sqlc.New(s.Pool).MessagePageThoughts(ctx, sqlc.MessagePageThoughtsParams{Tenant: t.Tenant, App: t.App, Conversation: t.Conversation, ActorRole: t.Role, Actor: t.User, Messages: ids})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		v := storedThought(r)
		result[r.MessageID] = append(result[r.MessageID], v)
	}
	return result, nil
}
