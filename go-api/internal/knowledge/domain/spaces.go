package domain

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

// SpaceQuery references an external control space. The adapter resolves
// the app's binding and issues a scoped capability before calling KnowledgeFS.
type SpaceQuery struct {
	Caller                             Caller
	ControlSpace, QueryID, Query, Mode string
	Images                             []QueryImage
	Filters                            Object
}
type QueryImage struct {
	Upload, Media string
	Size          int64
	Grant         string `json:"-"`
}
type SpaceItem struct {
	Node        string   `json:"node_id"`
	Text        string   `json:"text"`
	Projections []string `json:"projection_ids"`
	Sources     []string `json:"sources"`
	Score       float64  `json:"score"`
	Citation    Object   `json:"citation"`
}
type SpaceResult struct {
	AnswerTrace string      `json:"answer_trace_id"`
	Items       []SpaceItem `json:"items"`
	Mode        string      `json:"mode"`
	Trace       string      `json:"trace_id"`
	Metrics     struct {
		Flags   []string `json:"degradation_flags"`
		TotalMS float64  `json:"total_ms"`
	} `json:"metrics"`
}
type SpaceRetrieve func(context.Context, SpaceQuery) (SpaceResult, error)
type AutomaticFilterRequest struct {
	Caller Caller
	Query  string
	Spaces []string
	Model  *Model
}
type AutomaticFilter struct {
	Conditions     []Condition
	Usage, Metrics Object
}

// RetrievalCapability is issued for retrieveEvidence after checking the
// caller's app binding. It cannot be populated from a graph or an HTTP form.
type RetrievalCapability struct {
	Tenant, App, ControlSpace, Space, Trace string
	Token                                   string `json:"-"`
}
type IssueRetrieval func(ctx context.Context, caller Caller, controlSpace string) (RetrievalCapability, error)

// SpaceFilters converts stored workflow keys to KnowledgeFS request aliases.
// The draft editor also includes the aliases when comparing saved graphs.
func SpaceFilters(raw Object) (Object, error) {
	normalized := Object{}
	seen := map[string]bool{}
	for key, value := range raw {
		switch key {
		case "created_after", "created_before", "custom_metadata", "document_types", "freshness_statuses", "node_kinds", "source_ids":
			a, b, _ := strings.Cut(key, "_")
			key = a + strings.ToUpper(b[:1]) + b[1:]
		case "createdAfter", "createdBefore", "customMetadata", "documentTypes", "freshnessStatuses", "nodeKinds", "sourceIds", "entities", "languages", "tags":
		default:
			return nil, errors.New("Invalid knowledge retrieval filters")
		}
		if seen[key] {
			return nil, errtext.New("Duplicate knowledge retrieval filter")
		}
		seen[key] = true
		if value != nil {
			normalized[key] = value
		}
	}
	return normalized, nil
}

func DetectQueryImage(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return "image/gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	default:
		return ""
	}
}
