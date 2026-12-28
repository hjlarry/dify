package nodes

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Answer renders complete output independently from streaming. Segment
// offsets count Unicode code points, matching Graphon's recorded offsets.
func Answer(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
	var text strings.Builder
	files := []engine.File{}
	var ends []int
	length := 0
	for _, seg := range in.Node.Template() {
		if err := ctx.Err(); err != nil {
			return engine.Result{}, err
		}
		part := seg.Text
		if seg.Selector != nil {
			v, _ := in.Variables.Get(seg.Selector)
			part = v.Markdown()
			switch v.Kind() {
			case engine.FileKind:
				files = append(files, v.Raw().(engine.File))
			case engine.ArrayFile:
				for _, file := range v.Raw().([]any) {
					files = append(files, file.(engine.File))
				}
			}
		}
		text.WriteString(part)
		length += utf8.RuneCountInString(part)
		ends = append(ends, length)
	}
	attachments, err := engine.Typed(engine.ArrayFile, files)
	if err != nil {
		return engine.Result{}, err
	}
	return engine.Result{
		Inputs: engine.Fields{}, Outputs: engine.Fields{"answer": text.String(), "files": attachments},
		Order: []string{"answer", "files"}, SegmentEnds: ends,
	}, nil
}
