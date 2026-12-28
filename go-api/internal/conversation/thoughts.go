package conversation

import (
	"context"
	"encoding/json"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/usecase"
)

func (s *Service) publishThought(ctx context.Context, t domain.Turn, v *domain.Thought, send usecase.Emit) error {
	if err := s.Store.SaveThought(ctx, t, v); err != nil {
		return err
	}
	if send == nil {
		return nil
	}
	data := object{"id": v.ID, "position": v.Position, "thought": v.Text, "observation": v.Observation,
		"tool": v.Tool, "tool_labels": v.Labels, "tool_input": v.Input, "message_files": v.Files}
	if t.Mode == "agent" {
		raw, err := json.Marshal(v.Meta)
		if err != nil {
			return err
		}
		if a := domain.Activity(string(raw)); a != nil {
			data["tool_activity"] = a
		}
	}
	return usecase.Send(send, usecase.Frame(t, "agent_thought", data))
}
