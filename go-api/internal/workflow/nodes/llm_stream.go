package nodes

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

var (
	openThink  = regexp.MustCompile(`(?i)<think(?:\s[^<>]{0,512})?>`)
	closeThink = regexp.MustCompile(`(?i)</think>`)
	blankLines = regexp.MustCompile(`\n\s*\n`)
)

// Model output can split either tag at any token boundary. Hold only a
// possible tag suffix. The final variable normalizes whitespace while the
// live stream preserves the original token boundaries.
type modelStream struct {
	id                        string
	emit                      engine.Emit
	separate, inside, started bool
	hold                      string
	text, current             strings.Builder
	reasons                   []string
}

func (s *modelStream) feed(part string) error {
	if !s.separate {
		return s.write(part)
	}
	work := s.hold + part
	s.hold = ""
	for work != "" {
		tag := openThink
		if s.inside {
			tag = closeThink
		}
		indices := tag.FindStringIndex(work)
		if indices == nil {
			end := len(work) - partialTag(work, s.inside)
			s.hold = strings.Clone(work[end:])
			return s.write(work[:end])
		}
		if err := s.write(work[:indices[0]]); err != nil {
			return err
		}
		if s.inside {
			s.endBlock()
		}
		s.inside = !s.inside
		work = work[indices[1]:]
	}
	return nil
}

func partialTag(work string, inside bool) int {
	at := strings.LastIndexByte(work, '<')
	if at < 0 {
		return 0
	}
	tail := work[at:]
	if len(tail) > 519*utf8.UTFMax {
		return 0
	}
	tag := "<think"
	if inside {
		tag = "</think>"
	}
	if len(tail) <= len(tag) && strings.EqualFold(tag[:len(tail)], tail) {
		return len(tail)
	}
	if !inside && len(tail) > len(tag) && strings.EqualFold(tail[:len(tag)], tag) &&
		strings.ContainsRune(" \t\n\r\f", rune(tail[len(tag)])) && !strings.Contains(tail, ">") && utf8.RuneCountInString(tail) <= 519 {
		return len(tail)
	}
	return 0
}

func (s *modelStream) write(piece string) error {
	field := "text"
	if s.inside {
		field = "reasoning_content"
		s.current.WriteString(piece)
		if piece != "" {
			s.started = true
		}
	} else {
		if s.text.Len() == 0 && s.separate {
			piece = strings.TrimLeftFunc(piece, unicode.IsSpace)
		}
		s.text.WriteString(piece)
	}
	if piece == "" || s.emit == nil {
		return nil
	}
	return s.emit(engine.Chunk{Selector: engine.Selector{s.id, field}, Reasoning: s.inside, Text: piece})
}

func (s *modelStream) endBlock() {
	if content := strings.TrimSpace(s.current.String()); content != "" {
		s.reasons = append(s.reasons, content)
	}
	s.current.Reset()
}

func (s *modelStream) finish() (string, string, error) {
	if !s.separate {
		return s.text.String(), "", nil
	}
	if err := s.write(s.hold); err != nil {
		return "", "", err
	}
	s.endBlock()
	if s.started && s.emit != nil {
		if err := s.emit(engine.Chunk{Selector: engine.Selector{s.id, "reasoning_content"}, Reasoning: true, Final: true}); err != nil {
			return "", "", err
		}
	}
	return strings.TrimSpace(blankLines.ReplaceAllString(s.text.String(), "\n\n")), strings.Join(s.reasons, "\n"), nil
}
