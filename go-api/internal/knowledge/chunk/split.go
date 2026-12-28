package chunk

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type Chunk struct {
	Content  string
	Children []string
}

var separators = []string{"\n\n", "。", ". ", " ", ""}
var sentence = regexp.MustCompile(`. `)
var spaces = regexp.MustCompile(` +`)

type splitter struct {
	size, overlap int
	separator     string
	fixed         bool
}

func separator(raw string) (string, error) {
	// The console sends either actual delimiters or escaped text, including
	// literal backslash-n, backslash-t and Unicode escapes.
	var out strings.Builder
	raw = strings.ReplaceAll(raw, `\n`, "\n")
	for raw != "" {
		if raw[0] != '\\' {
			r, n := utf8.DecodeRuneInString(raw)
			out.WriteRune(r)
			raw = raw[n:]
			continue
		}
		if len(raw) > 1 && !strings.ContainsRune("abfnrtv\\\"'xuU01234567", rune(raw[1])) {
			out.WriteByte('\\')
			raw = raw[1:]
			continue
		}
		r, _, tail, err := strconv.UnquoteChar(raw, 0)
		if err != nil {
			return "", domain.Invalid("Invalid segmentation separator.")
		}
		out.WriteRune(r)
		raw = tail
	}
	return out.String(), nil
}

func newSplitter(s *domain.Segmentation, automatic bool, limit int) (splitter, error) {
	if automatic {
		return splitter{size: 500, overlap: 50}, nil
	}
	var out splitter
	if s == nil {
		return out, domain.Invalid("No segmentation found in rules.")
	}
	if s.Tokens < 50 || s.Tokens > limit {
		return out, domain.Invalid(fmt.Sprintf("Custom segment length should be between 50 and %d.", limit))
	}
	if s.Overlap < 0 || s.Overlap >= s.Tokens {
		return out, domain.Invalid("Invalid chunk overlap.")
	}
	raw := "\n"
	if s.Separator != nil {
		raw = *s.Separator
	} else if s.Delimiter != nil {
		raw = *s.Delimiter
	}
	sep, err := separator(raw)
	return splitter{size: s.Tokens, overlap: s.Overlap, separator: sep, fixed: true}, err
}

func (s splitter) split(ctx context.Context, text string) ([]string, error) {
	var out []string
	if !s.fixed {
		err := s.recursive(ctx, text, separators, false, &out)
		return out, err
	}
	for {
		piece, rest, ok := text, "", false
		if s.separator != "" {
			piece, rest, ok = strings.Cut(text, s.separator)
		}
		if utf8.RuneCountInString(piece) > s.size {
			if err := s.recursive(ctx, piece, separators, true, &out); err != nil {
				return nil, err
			}
		} else if piece != "" {
			out = append(out, piece)
		}
		if !ok {
			return out, ctx.Err()
		}
		text = rest
	}
}

// The first level of custom splitting uses literal matching. Subsequent
// levels and automatic mode select a separator by regex, then split on the
// literal text. Every separator is kept at the end of its preceding part.
func (s splitter) recursive(ctx context.Context, text string, seps []string, fixed bool, out *[]string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var sep string
	var rest []string
	for i, v := range seps {
		if strings.Contains(text, v) || !fixed && v == ". " && sentence.MatchString(text) {
			sep, rest = v, seps[i+1:]
			break
		}
	}
	if sep == "" {
		return s.characters(ctx, text, fixed, out)
	}
	if fixed && sep == " " {
		text = spaces.ReplaceAllString(text, " ")
	}
	type piece struct{ start, size int }
	var window []piece
	total, end := 0, 0
	flush := func() {
		if len(window) > 0 {
			if v := strings.TrimSpace(text[window[0].start:end]); v != "" {
				*out = append(*out, v)
			}
		}
	}
	for start := 0; start < len(text); {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := strings.Index(text[start:], sep)
		next := len(text)
		if n >= 0 {
			next = start + n + len(sep)
		}
		part := text[start:next]
		size := utf8.RuneCountInString(part)
		if part == "\n" {
			start = next
			continue
		}
		if size >= s.size {
			flush()
			total, window = 0, window[:0]
			if err := s.recursive(ctx, part, rest, false, out); err != nil {
				return err
			}
		} else {
			if total+size > s.size {
				flush()
				for len(window) > 0 && (total > s.overlap || total+size > s.size) {
					total -= window[0].size
					window = window[1:]
				}
			}
			window = append(window, piece{start, size})
			total += size
		}
		end, start = next, next
	}
	flush()
	return nil
}

// Character size is independent of the embedding tokenizer. The fixed
// splitter starts a fresh overlap accumulator after emitting each chunk.
func (s splitter) characters(ctx context.Context, text string, fixed bool, out *[]string) error {
	chars := []rune(text)
	carried := 0
	for start := 0; start < len(chars); {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := min(len(chars), start+s.size)
		v := string(chars[start:end])
		if !fixed {
			v = strings.TrimSpace(v)
		}
		if v != "" {
			*out = append(*out, v)
		}
		if end == len(chars) {
			break
		}
		overlap := s.overlap
		if fixed {
			overlap = min(overlap, s.size-carried)
			carried = overlap + 1
		}
		start = end - overlap
	}
	return nil
}

func stripPeriod(text string) string {
	if strings.HasPrefix(text, ".") || strings.HasPrefix(text, "。") {
		_, size := utf8.DecodeRuneInString(text)
		return strings.TrimSpace(text[size:])
	}
	return text
}

func Split(ctx context.Context, text, form string, rule domain.Object, limit int) ([]Chunk, error) {
	r, err := domain.DecodeRules(rule["rules"])
	if err != nil {
		return nil, err
	}
	auto := rule["mode"] == "automatic"
	hierarchical := form == "hierarchical_model"
	full := hierarchical && r.Parent == "full-doc"
	var child splitter
	if hierarchical {
		if r.Sub == nil {
			return nil, domain.Invalid("No subchunk segmentation found in rules.")
		}
		if child, err = newSplitter(r.Sub, auto, limit); err != nil {
			return nil, err
		}
	}
	parts := []string{text}
	if !full {
		parent, err := newSplitter(r.Split, auto, limit)
		if err != nil {
			return nil, err
		}
		if parts, err = parent.split(ctx, clean(text, r.Pre)); err != nil {
			return nil, err
		}
	}
	out := make([]Chunk, 0, len(parts))
	for _, part := range parts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !full && strings.TrimSpace(part) == "" {
			continue
		}
		switch {
		case full:
		case hierarchical:
			part = stripPeriod(part)
		default:
			part = leading.ReplaceAllString(part, "")
			if form != "qa_model" {
				part = strings.TrimSpace(part)
			}
		}
		if part == "" && !full {
			continue
		}
		unit := Chunk{Content: part}
		if hierarchical {
			unit.Children, err = child.children(ctx, part)
			if err != nil {
				return nil, err
			}
		}
		out = append(out, unit)
	}
	return out, nil
}

func Children(ctx context.Context, text string, rule domain.Object, limit int) ([]string, error) {
	r, err := domain.DecodeRules(rule["rules"])
	if err != nil {
		return nil, err
	}
	s, err := newSplitter(r.Sub, rule["mode"] == "automatic", limit)
	if err != nil {
		return nil, err
	}
	return s.children(ctx, text)
}

func (s splitter) children(ctx context.Context, text string) ([]string, error) {
	parts, err := s.split(ctx, text)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, v := range parts {
		if strings.TrimSpace(v) == "" {
			continue
		}
		if v = stripPeriod(v); v != "" {
			out = append(out, v)
		}
	}
	return out, nil
}
