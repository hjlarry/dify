package adapter

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	resource "go.opentelemetry.io/proto/otlp/resource/v1"
	trace "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

const maxTraceRequest = 3_000_000

var errTraceEncoding = errors.New("invalid application trace")

func otlpAttrs(attrs map[string]any) []*common.KeyValue {
	out := make([]*common.KeyValue, 0, len(attrs))
	for _, key := range slices.Sorted(maps.Keys(attrs)) {
		a := &common.AnyValue{}
		switch v := attrs[key].(type) {
		case nil:
			continue
		case string:
			a.Value = &common.AnyValue_StringValue{StringValue: v}
		case bool:
			a.Value = &common.AnyValue_BoolValue{BoolValue: v}
		case int32:
			a.Value = &common.AnyValue_IntValue{IntValue: int64(v)}
		case int64:
			a.Value = &common.AnyValue_IntValue{IntValue: v}
		case float64:
			if v >= math.MinInt64 && v < math.MaxInt64 && math.Trunc(v) == v {
				a.Value = &common.AnyValue_IntValue{IntValue: int64(v)}
			} else {
				a.Value = &common.AnyValue_DoubleValue{DoubleValue: v}
			}
		default:
			value, _ := json.Marshal(v)
			a.Value = &common.AnyValue_StringValue{StringValue: string(value)}
		}
		out = append(out, &common.KeyValue{Key: key, Value: a})
	}
	return out
}

func newTraceRequest() *collector.ExportTraceServiceRequest {
	scope := &trace.ScopeSpans{Scope: &common.InstrumentationScope{Name: "dify", Version: "1"}}
	unit := &trace.ResourceSpans{Resource: &resource.Resource{Attributes: otlpAttrs(map[string]any{"service.name": "dify"})}, ScopeSpans: []*trace.ScopeSpans{scope}}
	return &collector.ExportTraceServiceRequest{ResourceSpans: []*trace.ResourceSpans{unit}}
}

func otlpNanos(t time.Time) uint64 {
	// The original encoder converts a microsecond-resolution timestamp through
	// Unix seconds before scaling to nanoseconds.
	return uint64((float64(t.Unix()) + float64(t.Nanosecond()/1000)/1e6) * 1e9)
}

func encodeTrace(provider, project string, t domain.TraceTree, limit int) ([]*collector.ExportTraceServiceRequest, domain.TraceExportResult, error) {
	var chunks []*collector.ExportTraceServiceRequest
	result := domain.TraceExportResult{ProviderID: t.TraceID, SpanURLs: map[string]string{}}
	id, err := uuid.Parse(t.TraceID)
	if err != nil || len(t.Spans) == 0 {
		return nil, result, errTraceEncoding
	}
	project = strings.TrimRight(project, "/")
	switch provider {
	case "langfuse":
		if project != "" {
			result.TraceURL = project + "/traces/" + t.TraceID
		}
	case "langsmith":
		result.ProviderID = id.String()
		if strings.Contains(project, "/projects/p/") {
			result.TraceURL = project + "/r/" + result.ProviderID
		}
	default:
		return nil, result, errTraceEncoding
	}
	size := 0
	var group *trace.ScopeSpans
	for i, s := range t.Spans {
		sid, err := hex.DecodeString(s.ID)
		if err != nil || len(sid) != 8 {
			return nil, result, errTraceEncoding
		}
		var parent []byte
		if s.Parent != nil {
			parent, err = hex.DecodeString(*s.Parent)
			if err != nil || len(parent) != 8 {
				return nil, result, errTraceEncoding
			}
		}
		status := &trace.Status{Code: trace.Status_STATUS_CODE_OK}
		if s.Status == "error" {
			status.Code = trace.Status_STATUS_CODE_ERROR
		}
		if s.Error != nil {
			status.Message = *s.Error
		}
		var attrs map[string]any
		if provider == "langfuse" {
			attrs = langfuseAttrs(t, i)
			if result.TraceURL != "" {
				result.SpanURLs[s.ID] = result.TraceURL + "?observation=" + s.ID
			}
		} else {
			attrs = langsmithAttrs(t, i, id)
			if result.TraceURL != "" {
				result.SpanURLs[s.ID] = project + "/r/" + attrs["langsmith.span.id"].(string)
			}
		}
		span := &trace.Span{TraceId: id[:], SpanId: sid, ParentSpanId: parent, Name: s.Name,
			StartTimeUnixNano: otlpNanos(s.Start), EndTimeUnixNano: otlpNanos(s.End),
			Kind: trace.Span_SPAN_KIND_INTERNAL, Flags: 1, Status: status, Attributes: otlpAttrs(attrs)}
		n := proto.Size(span)
		if group == nil || n+size > limit {
			req := newTraceRequest()
			chunks = append(chunks, req)
			group = req.ResourceSpans[0].ScopeSpans[0]
			size = 0
		}
		group.Spans = append(group.Spans, span)
		size += n
	}
	return chunks, result, nil
}
