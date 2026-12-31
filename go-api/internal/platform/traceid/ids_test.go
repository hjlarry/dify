package traceid_test

import (
	"fmt"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/traceid"
)

// api/providers/trace/trace-sdk/src/dify_trace_sdk/ids.py at 1.21.1.
func TestTraceRecordIDs(t *testing.T) {
	for _, tt := range []struct{ logical, trace, span string }{
		{"reply-中文", "fd981ad87fc2ec17a6f51109e2fcd3a4", "bd2765db0eed427a"},
		{"00000000000000000000000000000000", "e150f5679188bb4126df05eda4da4b9b", "9b149902e1bb419b"},
		{"53A3A411-AB91-4908-87FC-733A1B517ACB", "53a3a411ab91490887fc733a1b517acb", "c235033f0385af07"},
	} {
		if fmt.Sprintf("%x", traceid.Trace(tt.logical)) != tt.trace || fmt.Sprintf("%x", traceid.Span(tt.logical)) != tt.span {
			t.Error(tt.logical)
		}
	}
}
