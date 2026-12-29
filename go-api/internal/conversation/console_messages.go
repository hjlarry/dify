package conversation

import (
	"context"
	"encoding/json"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
)

func (s *Service) ConsoleMessages(ctx context.Context, c domain.Caller, conversation, cursor, single string, owner bool, limit int) (object, error) {
	rows, more, err := s.Store.ConsoleMessages(ctx, c, conversation, cursor, single, owner, limit)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(rows))
	if single == "" && c.Mode == "agent" {
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
	}
	exchanges, err := s.directHandoffs(ctx, c, conversation, ids)
	if err != nil {
		return nil, err
	}
	var cards map[string][]object
	if len(exchanges) > 0 {
		cards, err = s.replyFiles(ctx, c, conversation, ids, false)
		if err != nil {
			return nil, err
		}
	}
	data := make([]object, 0, len(rows))
	for _, item := range rows {
		r := item.Record
		view, err := s.message(ctx, c, r.Conversation, item.Message, cards[r.ID])
		if err != nil {
			return nil, err
		}
		if json.Valid([]byte(r.Message)) {
			view["message"] = json.RawMessage(r.Message)
		} else {
			view["message"] = nil
		}
		view["workflow_run_id"] = optional(r.WorkflowRunID.String())
		view["from_source"] = r.FromSource
		view["from_end_user_id"] = optional(r.FromEndUserID.String())
		view["from_account_id"] = optional(r.FromAccountID.String())
		view["annotation"], view["annotation_hit_history"] = nil, nil
		feedbacks := make([]object, len(item.Feedbacks))
		for i, f := range item.Feedbacks {
			var account any
			if f.Account != "" {
				account = object{"id": f.Account, "name": f.Name, "email": f.Email}
			}
			feedbacks[i] = object{"from_source": f.FromSource, "from_end_user_id": optional(f.FromEndUserID.String()), "from_account": account, "content": f.Content, "rating": f.Rating}
		}
		view["feedbacks"] = feedbacks
		if single != "" {
			return view, nil
		}
		if c.Mode == "agent" {
			applyHandoff(view, exchanges[r.ID], r.Status, r.Error, r.Metadata)
		}
		data = append(data, view)
	}
	return object{"data": data, "limit": limit, "has_more": more}, nil
}
