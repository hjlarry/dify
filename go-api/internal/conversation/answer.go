package conversation

import (
	"context"
	"errors"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/moderation"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/usecase"
)

var errReplaced = errors.New("output replaced")

// answer owns the user-visible transcript for a single model or agent turn.
// On a provider failure the persisted answer may contain approved deltas only.
type answer struct {
	turn domain.Turn
	send usecase.Emit
	rule moderation.Rule
	gate *moderation.Output
	text strings.Builder
}

func (a *answer) append(ctx context.Context, text string) error {
	if a.send == nil {
		a.text.WriteString(text)
		return nil
	}
	return a.deliver(a.gate.Append(ctx, text))
}

func (a *answer) deliver(text string, replace bool, err error) error {
	if err != nil {
		return err
	}
	previous := a.text.Len()
	if replace {
		a.text.Reset()
	}
	a.text.WriteString(text)
	if replace && previous > 0 {
		err = usecase.Send(a.send, usecase.Frame(a.turn, "message_replace", usecase.Object{"answer": text}))
	} else {
		err = usecase.Delta(a.turn, a.send, text)
	}
	if err == nil && replace {
		return errReplaced
	}
	return err
}

func (a *answer) finish(ctx context.Context, out *domain.DirectResult, err error) error {
	if a.send == nil {
		if err != nil {
			// An interrupted blocking response has not passed Complete yet.
			if !a.rule.HasOutput() {
				out.Answer = domain.StoredAnswer(a.text.String())
			}
			return err
		}
		text, err := a.rule.Complete(ctx, a.text.String())
		if err == nil {
			out.Answer = domain.StoredAnswer(text)
		}
		return err
	}
	if err == nil {
		err = a.deliver(a.gate.Flush(ctx))
	}
	out.Answer = domain.StoredAnswer(a.text.String())
	if errors.Is(err, errReplaced) {
		return nil
	}
	return err
}
