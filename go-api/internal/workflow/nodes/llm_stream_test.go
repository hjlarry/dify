package nodes

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestModelStreamEveryTagBoundary(t *testing.T) {
	sample := "  <ThInK id=\"9\">甲 </think> 你\n\n\n好<THINK>乙</THINK>！ <think>丙</thi"
	for split := range len(sample) + 1 {
		if split < len(sample) && !utf8.RuneStart(sample[split]) {
			continue
		}
		var answer, panel strings.Builder
		end := 0
		s := modelStream{id: "m", separate: true, emit: func(c engine.Chunk) error {
			if c.Reasoning {
				if c.Selector[1] != "reasoning_content" {
					t.Fatal(c)
				}
				panel.WriteString(c.Text)
				if c.Final {
					end++
				}
			} else {
				answer.WriteString(c.Text)
			}
			return nil
		}}
		if err := s.feed(sample[:split]); err != nil {
			t.Fatal(err)
		}
		if err := s.feed(sample[split:]); err != nil {
			t.Fatal(err)
		}
		text, reason, err := s.finish()
		if err != nil || text != "你\n\n好！" || reason != "甲\n乙\n丙</thi" || panel.String() != "甲 乙丙</thi" || answer.String() != "你\n\n\n好！ " || end != 1 {
			t.Fatalf("%d %q %q %q %q %d %v", split, text, reason, panel.String(), answer.String(), end, err)
		}
	}
	var tagged modelStream
	if err := tagged.feed(sample); err != nil {
		t.Fatal(err)
	}
	if a, r, err := tagged.finish(); err != nil || a != sample || r != "" {
		t.Fatal(a, r, err)
	}
}
func TestRejectModelPanelChunk(t *testing.T) {
	stop := errors.New("disconnect")
	s := modelStream{id: "m", separate: true, emit: func(engine.Chunk) error { return stop }}
	if err := s.feed("<think>x</think>answer"); !errors.Is(err, stop) || s.text.Len() != 0 {
		t.Fatal(err, s.text.String())
	}
}
