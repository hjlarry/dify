package usecase

import (
	"context"
	"errors"

	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/internal/knowledge/chunk"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

// Ingest performs all I/O outside the transactions that checkpoint the job.
// Advancing to indexing hands ownership of the same job to Refresh.
func (s *Service) Ingest(ctx context.Context, j domain.Job) error {
	if j.Kind != "ingest" {
		return domain.ErrLease
	}
	d, err := s.Store.ReadIndexSource(ctx, j.Scope(), j.Document, "")
	if errors.Is(err, domain.ErrDocument) || err == nil && !d.Pending() {
		return s.Store.Finish(ctx, j, nil)
	}
	if err != nil {
		return err
	}
	a, err := s.importActor(ctx, j)
	if err != nil {
		return err
	}
	advance := func(step domain.IngestStep) error {
		var e error
		d, e = s.Store.AdvanceIngest(ctx, j, a, d, step)
		return e
	}
	if d.Status == "indexing" {
		return advance(domain.IngestStep{Next: "indexing"})
	}
	var version string
	if d.Source.Type == "notion_import" {
		info := d.Source.Info
		token, e := s.storedNotionToken(ctx, a.Tenant, info)
		if e == nil {
			version, e = s.Notion.LastEdited(ctx, token, domain.Text(info["notion_page_id"]), domain.Text(info["type"]))
		}
		if e != nil {
			if d.CanRestoreNotion() {
				return advance(domain.IngestStep{Next: "error", Reason: "Unable to check the Notion page."})
			}
			return e
		}
		if d.CanRestoreNotion() && version != "" && version == info["last_edited_time"] {
			return advance(domain.IngestStep{Next: "unchanged", Version: version})
		}
	}
	if err = advance(domain.IngestStep{Next: "parsing"}); err != nil || d.Document == "" {
		return err
	}
	text, err := s.extractSource(ctx, a, d.Source, true)
	if err != nil {
		return err
	}
	if err = advance(domain.IngestStep{Next: "splitting", Version: version}); err != nil || d.Document == "" {
		return err
	}
	chunks, err := s.splitSource(ctx, a, d, text)
	if err != nil {
		return err
	}
	if len(chunks) == 0 {
		return domain.ErrNoChunks
	}
	if d.Technique == "high_quality" {
		model, e := s.model(ctx, a, "text-embedding", d.ModelProvider, d.Model)
		if e != nil {
			return e
		}
		if e = s.admitVectors(ctx, a, d, model, chunks); e != nil {
			return e
		}
		if e = s.countChunks(ctx, model, chunks); e != nil {
			return e
		}
	}
	return advance(domain.IngestStep{Next: "indexing", Chunks: chunks})
}

func (s *Service) splitSource(ctx context.Context, a domain.Scope, d domain.IndexSource, text string) ([]domain.IndexChunk, error) {
	units, err := chunk.Split(ctx, text, d.Form, d.Rule, s.SegmentLimit)
	if err != nil {
		return nil, err
	}
	out := make([]domain.IndexChunk, 0, len(units))
	if d.Form != "qa_model" {
		for _, unit := range units {
			out = append(out, domain.IndexChunk{SegmentInput: domain.SegmentInput{Content: &unit.Content}, Children: unit.Children})
		}
		return out, nil
	}

	// Ten independent prompts per round. Flatten by source position, regardless
	// of completion order, to keep segment positions stable across retries.
	for start := 0; start < len(units); start += 10 {
		batch := units[start:min(start+10, len(units))]
		pairs := make([][]Question, len(batch))
		group, call := errgroup.WithContext(ctx)
		for i, unit := range batch {
			group.Go(func() error {
				result, e := s.questions(call, a, unit.Content, d.Language)
				pairs[i] = result
				return e
			})
		}
		if err = group.Wait(); err != nil {
			return nil, err
		}
		for _, questions := range pairs {
			for _, p := range questions {
				out = append(out, domain.IndexChunk{SegmentInput: domain.SegmentInput{Content: &p.Question, Answer: &p.Answer}})
			}
		}
	}
	return out, nil
}

func (s *Service) countChunks(ctx context.Context, m provider.Model, chunks []domain.IndexChunk) error {
	if s.TokenCounter == nil {
		return provider.ErrMissing
	}
	for start := 0; start < len(chunks); start += 100 {
		batch := chunks[start:min(start+100, len(chunks))]
		texts := make([]string, len(batch))
		for i, v := range batch {
			texts[i] = *v.Content
		}
		counts, err := s.TokenCounter.EmbeddingTokens(ctx, m, texts)
		if err != nil {
			return err
		}
		if len(counts) != len(batch) {
			return provider.ErrProtocol
		}
		for i, n := range counts {
			if n < 0 {
				return provider.ErrProtocol
			}
			batch[i].Tokens = n
		}
	}
	return nil
}

func (s *Service) admitVectors(ctx context.Context, a domain.Scope, d domain.IndexSource, m provider.Model, chunks []domain.IndexChunk) error {
	if s.Auth.Config.Edition != "CLOUD" || d.Technique != "high_quality" {
		return nil
	}
	n, sample := domain.VectorWorkload(d.Form, d.NeedSummary, chunks)
	if n == 0 || sample == "" {
		return nil
	}
	k, err := s.Store.Index(ctx, a.Tenant, a.Dataset)
	if err != nil || k.Backend != "tidb_on_qdrant" {
		return err
	}
	return s.reservePoints(ctx, a, d.Document, n, sample, m)
}

func (s *Service) reservePoints(ctx context.Context, a domain.Scope, document string, n int, sample string, m provider.Model) error {
	return s.reserveBatch(ctx, a.Tenant, document, n, func() (int, error) {
		vectors, err := s.embed(ctx, m, "document", []string{sample}, nil)
		if err != nil {
			return 0, err
		}
		if len(vectors) == 0 {
			return 0, domain.ErrVectorUsage
		}
		return len(vectors[0]), nil
	})
}

// Resolve the dimension lazily. Only legacy documents need a model probe,
// and plans without an estimated limit need no probe at all.
func (s *Service) reserveBatch(ctx context.Context, tenant, document string, n int, dimension func() (int, error)) error {
	sub, err := s.Auth.SaaS.Subscription(ctx, tenant, true)
	if err != nil {
		return domain.ErrVectorUsage
	}
	threshold, err := domain.VectorThreshold(s.VectorThresholds, sub.Plan)
	if err != nil || threshold == 0 {
		return err
	}
	usage, err := s.Auth.SaaS.VectorSpace(ctx, tenant, false)
	if err != nil || usage.UsageUnknown {
		return domain.ErrVectorUsage
	}
	dim, err := dimension()
	if err != nil {
		return err
	}
	b, err := domain.NewVectorBudget(usage.Size, usage.Limit, threshold, n, dim)
	if err != nil {
		return err
	}
	return s.Store.ReserveVectorSpace(ctx, tenant, document, b)
}
