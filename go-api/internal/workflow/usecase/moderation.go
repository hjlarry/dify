package usecase

import (
	"context"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/moderation"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

var errOutputBlocked = errtext.New("Output moderation stopped workflow execution.")

// chatOutput is downstream of Graphon's visibility filter. Only checked
// text enters the event journal. A checkpoint carries the unchecked tail
// alongside the private engine cursor, within the same encrypted envelope.
type chatOutput struct {
	gate   *moderation.Output
	answer strings.Builder
}

func (h *History) moderate(rule moderation.Rule, unchecked string) error {
	if !rule.HasOutput() {
		if unchecked != "" {
			return engine.ErrCheckpoint
		}
		return nil
	}
	h.output = &chatOutput{gate: rule.Resume(h.Position.Answer, unchecked)}
	h.output.answer.WriteString(h.Position.Answer)
	return nil
}

func (h *History) writeAnswer(ctx context.Context, text string, selector engine.Selector, replace bool) error {
	if text == "" {
		return nil
	}
	kind := "text_chunk"
	data := engine.Fields{"text": text, "from_variable_selector": selector}
	if h.output != nil {
		if replace {
			if h.output.answer.Len() > 0 {
				kind = "message_replace"
				data = engine.Fields{"answer": text}
			}
			h.output.answer.Reset()
		}
		h.output.answer.WriteString(text)
	}
	event, err := Frame(h.Job, kind, data)
	if err != nil {
		return err
	}
	return h.Store.Record(ctx, h.Job, domain.Change{Events: []domain.StreamEvent{event}})
}

func (h *History) flushOutput(ctx context.Context, out *engine.Outcome) error {
	if h.output == nil {
		return nil
	}
	text, replace, err := h.output.gate.Flush(ctx)
	if err != nil {
		return err
	}
	if err = h.writeAnswer(ctx, text, nil, replace); err != nil {
		return err
	}
	if h.output.gate.Stopped() && (out.Status == engine.Paused || out.Status == engine.Failed) {
		out.Status, out.Error = engine.Aborted, errOutputBlocked.Error()
	}
	out.Outputs = engine.Fields{"answer": h.output.answer.String()}
	return nil
}

// Node trace rows remain available to the owning application. Do not
// project unchecked model or container payloads onto the response stream.
func (h *History) nodeFrame(c *domain.Change, kind string, data engine.Fields) error {
	if h.output != nil {
		for _, key := range []string{"inputs", "outputs", "process_data", "execution_metadata", "metadata"} {
			if _, ok := data[key]; ok {
				data[key] = nil
			}
		}
		data["files"] = []any{}
	}
	return emitFrame(c, h.Job, kind, data)
}
