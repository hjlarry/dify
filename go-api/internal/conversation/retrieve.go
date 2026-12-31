package conversation

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func (s *Service) retrieve(ctx context.Context, g *generation, out *domain.DirectResult) (*knowledge.Result, error) {
	r, err := g.Search(g.mode)
	if err != nil || len(r.Datasets) == 0 {
		return nil, err
	}
	if s.Workflows.Knowledge == nil {
		return nil, knowledge.ErrRetrieval
	}
	start := time.Now()
	result, err := s.Workflows.Knowledge.Retrieve(ctx, r)
	if err != nil {
		return nil, err
	}
	s.Workflows.Telemetry.Activity(ctx, "dataset_retrieval", messageOperation(&g.Turn, start))
	if s.Store.Events != nil {
		elapsed := time.Since(start).Seconds()
		docs := make([]telemetry.RetrievedDocument, 0, len(result.Sources))
		for _, item := range result.Sources {
			m, _ := item["metadata"].(knowledge.Object)
			doc := telemetry.RetrievedDocument{Score: m["score"]}
			doc.Dataset, _ = m["dataset_id"].(string)
			doc.Name, _ = m["dataset_name"].(string)
			doc.Document, _ = m["document_id"].(string)
			doc.Segment, _ = m["segment_id"].(string)
			docs = append(docs, doc)
		}
		s.Store.Events.Retrieval(ctx, messageScope(g.Caller), g.Message, g.Trace, docs, elapsed)
	}
	if g.Config.Sources.Enabled {
		addSources(out, r, result)
	}
	return &result, nil
}

func addSources(out *domain.DirectResult, r knowledge.Search, result knowledge.Result) {
	for _, item := range result.Sources {
		source := nodes.RetrievalSource(item)
		source["title"] = item["title"]
		if r.RetrieverFrom != "dev" {
			for _, key := range []string{"hit_count", "word_count", "segment_position", "index_node_hash"} {
				source[key] = nil
			}
		}
		out.Sources = append(out.Sources, source)
	}
}

func (s *Service) AgentKnowledge(ctx context.Context, r domain.AgentKnowledgeRequest) (knowledge.Result, error) {
	q, err := r.Search()
	if err != nil {
		return knowledge.Result{}, err
	}
	if err = s.Store.AgentKnowledgeScope(ctx, q.Caller.Tenant, q.Caller.App, q.Datasets); err != nil {
		return knowledge.Result{}, err
	}
	if s.Workflows.Knowledge == nil {
		return knowledge.Result{}, knowledge.ErrRetrieval
	}
	if q.Caller.Role == "end-user" {
		_, err = s.Workflows.Knowledge.Store.RetrievalRole(ctx, q.Caller)
		if errors.Is(err, knowledge.ErrForbidden) {
			err = s.delegateSearch(ctx, &q)
		}
		if err != nil {
			return knowledge.Result{}, err
		}
	}
	return s.Workflows.Knowledge.Retrieve(ctx, q)
}

func (s *Service) delegateSearch(ctx context.Context, q *knowledge.Search) error {
	c := q.Caller
	wf := s.Workflows
	conversation, native, err := wf.Runs.KnowledgeChild(ctx, c.Tenant, c.App, c.User)
	if err != nil {
		return knowledge.ErrForbidden
	}
	child, err := wf.ChildAccess(ctx, c.Tenant, c.App, conversation, run.ChildIdentity{Run: native})
	if err != nil || child.Scope.Owner.User != c.User || child.Scope.Owner.Role != c.Role || !run.CallUUID(child.RootApp) || !child.AllowsDatasets(q.Datasets) {
		return knowledge.ErrForbidden
	}
	n, err := uuid.Parse(native)
	if err != nil {
		return knowledge.ErrForbidden
	}
	o := run.CallFileOwner{Parent: child.Work.Parent, Native: n.String(), Child: child.Work.ID, Context: conversation}
	for _, id := range q.Attachments {
		if _, err := wf.CallContent(ctx, o, "local_file", id); err != nil {
			return knowledge.ErrForbidden
		}
	}
	q.Caller.SourceApp = child.RootApp
	return nil
}
