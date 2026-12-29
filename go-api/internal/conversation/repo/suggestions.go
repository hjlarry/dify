package repo

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type SuggestionContext struct {
	Conversation, Latest string
	Config               map[string]any
}

func (s Store) Suggestions(ctx context.Context, c domain.Caller, message string) (SuggestionContext, error) {
	var out SuggestionContext
	if !c.Valid() || uuid.Validate(message) != nil {
		return out, domain.ErrMessage
	}
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		debug := c.Origin == "debugger"
		r, err := q.SuggestedQuestionsContext(ctx, sqlc.SuggestedQuestionsContextParams{
			Tenant: c.Tenant, App: c.App, Mode: c.Mode, Actor: c.User, ActorRole: c.Role, Debugger: debug, Message: message,
		})
		if err != nil {
			return noRow(err, domain.ErrMessage)
		}
		out.Conversation, out.Latest = r.Conversation, r.Latest
		var source string
		switch c.Mode {
		case "advanced-chat":
			if r.Features == "" {
				return nil
			}
			source = r.Features
		case "agent":
			row, err := q.SuggestedAgentFeatures(ctx, sqlc.SuggestedAgentFeaturesParams{Tenant: c.Tenant, App: c.App, Actor: c.User, ActorRole: c.Role, Conversation: r.Conversation, Debugger: debug})
			if err != nil {
				return noRow(err, domain.ErrConversation)
			}
			if row.Soul == "" && row.HasAgent {
				return domain.ErrConfigVersion
			}
			var soul struct {
				Features map[string]any `json:"app_features"`
			}
			if row.Soul != "" && json.Unmarshal([]byte(row.Soul), &soul) != nil {
				return domain.ErrConfig
			}
			if config, ok := soul.Features["suggested_questions_after_answer"].(map[string]any); ok {
				out.Config = config
				return nil
			}
		default:
			source = r.Overrides
			if source == "" && !r.HasConfig {
				return domain.ErrConfig
			}
		}
		out.Config = map[string]any{}
		if source != "" {
			var cfg struct {
				Settings map[string]any `json:"suggested_questions_after_answer"`
			}
			if json.Unmarshal([]byte(source), &cfg) != nil {
				return domain.ErrConfig
			}
			if cfg.Settings != nil {
				out.Config = cfg.Settings
			}
		} else if r.Settings != "" && json.Unmarshal([]byte(r.Settings), &out.Config) != nil {
			return domain.ErrConfig
		}
		if out.Config == nil {
			out.Config = map[string]any{}
		}
		return nil
	})
	return out, err
}
