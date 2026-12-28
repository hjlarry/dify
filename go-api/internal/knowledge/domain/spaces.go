package domain

import "context"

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
