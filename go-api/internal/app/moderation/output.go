package moderation

import (
	"context"
	"strings"
	"unicode/utf8"
)

// Output is owned by the response consumer. Text is returned only after the
// complete pending segment passes. Failure and replacement are both terminal.
type Output struct {
	rule    Rule
	pending strings.Builder
	size    int
	suffix  string
	stopped bool
	failure error
}

func (r Rule) Stream(prefix string) *Output {
	return r.Resume(prefix, "")
}

func (r Rule) Resume(prefix, unchecked string) *Output {
	o := &Output{rule: r, size: utf8.RuneCountInString(unchecked)}
	o.pending.WriteString(unchecked)
	o.remember(prefix)
	return o
}

// Pending must travel only inside an encrypted worker checkpoint. A resumed
// consumer checks it together with the next delta, using the original rule.
func (o *Output) Pending() string { return o.pending.String() }

func (o *Output) Stopped() bool { return o.stopped }

// A keyword can straddle two checked segments. Retain just enough approved
// text to catch the join, without resending approved content to a provider.
func (o *Output) remember(text string) {
	limit := 0
	for _, word := range o.rule.keywords {
		limit = max(limit, utf8.RuneCountInString(word)-1)
	}
	if limit == 0 {
		return
	}
	s := o.suffix + text
	i := len(s)
	for n := 0; i > 0 && n < limit; n++ {
		_, size := utf8.DecodeLastRuneInString(s[:i])
		i -= size
	}
	o.suffix = strings.Clone(s[i:])
}

// Append returns either an approved delta or a replacement for the whole answer.
func (o *Output) Append(ctx context.Context, text string) (delta string, replace bool, err error) {
	if o.stopped || o.failure != nil {
		return "", false, o.failure
	}
	if !o.rule.HasOutput() {
		return text, false, nil
	}
	o.pending.WriteString(text)
	o.size += utf8.RuneCountInString(text)
	if o.size < o.rule.limits.Buffer {
		return "", false, nil
	}
	return o.Flush(ctx)
}

func (o *Output) Flush(ctx context.Context) (delta string, replace bool, err error) {
	if o.size == 0 {
		return "", false, o.failure
	}
	text := o.pending.String()
	o.pending.Reset()
	o.size = 0
	flagged, err := o.rule.flagged(ctx, []string{o.suffix + text})
	if err != nil {
		o.failure = err
		return "", false, err
	}
	if flagged {
		o.stopped = true
		return o.rule.output, true, nil
	}
	o.remember(text)
	return text, false, nil
}

// Complete checks blocking results in independent character-counted segments.
func (r Rule) Complete(ctx context.Context, text string) (string, error) {
	if !r.HasOutput() {
		return text, nil
	}
	o := r.Stream("")
	remaining := text
	for remaining != "" {
		end := 0
		for i := 0; i < r.limits.Segment && end < len(remaining); i++ {
			_, n := utf8.DecodeRuneInString(remaining[end:])
			end += n
		}
		segment := remaining[:end]
		flagged, err := r.flagged(ctx, []string{o.suffix + segment})
		if err != nil {
			return "", err
		}
		if flagged {
			return r.output, nil
		}
		o.remember(segment)
		remaining = remaining[end:]
	}
	return text, nil
}
