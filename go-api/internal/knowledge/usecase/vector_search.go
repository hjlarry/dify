package usecase

import (
	"context"
	"math"
	"slices"

	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
)

func cosine(query, document []float64) float64 {
	if len(query) != len(document) {
		return 0
	}
	var dot, x, y float64
	for i, v := range query {
		w := document[i]
		dot += v * w
		x += v * v
		y += w * w
	}
	if x == 0 || y == 0 {
		return 0
	}
	return dot / (math.Sqrt(x) * math.Sqrt(y))
}

func (s *Service) vectorCandidates(ctx context.Context, caller domain.Caller, k domain.Index, documents []string, text, file string, o domain.Options) ([]domain.Point, error) {
	hybrid := o.Method == "hybrid_search"
	semantic := (hybrid || o.Method == "semantic_search") && (file == "" || k.Multimodal)
	fulltext := (hybrid || o.Method == "full_text_search") && text != ""
	if !semantic && !fulltext {
		return nil, nil
	}
	store := s.Vectors[k.Backend]
	if store == nil {
		return nil, domain.ErrVectorRoute
	}
	var byVector, byText []domain.Point
	var vector []float64
	g, work := errgroup.WithContext(ctx)
	if semantic {
		g.Go(func() error {
			a := domain.Scope{Tenant: k.Tenant}
			if caller.Role == "account" {
				a.Account = caller.User
			}
			m, err := s.model(work, a, "text-embedding", k.ModelProvider, k.Model)
			if err != nil {
				return err
			}
			m.App, m.User = caller.App, caller.User
			var texts, files []string
			if file != "" {
				files = []string{file}
			} else {
				texts = []string{text}
			}
			vectors, err := s.embed(work, m, "query", texts, files)
			if err != nil {
				return err
			}
			vector = vectors[0]
			threshold := o.Threshold
			if hybrid {
				threshold = 0
			}
			byVector, err = store.Search(work, k, domain.VectorQuery{Documents: documents, Vector: vector, Limit: o.TopK, Threshold: threshold})
			if err == nil {
				byVector = slices.DeleteFunc(byVector, func(p domain.Point) bool { return p.Score < threshold })
			}
			return err
		})
	}
	if fulltext {
		g.Go(func() error {
			var err error
			byText, err = store.Search(work, k, domain.VectorQuery{Documents: documents, Text: text, Limit: o.TopK})
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	if hybrid && o.Weights != nil {
		// Qdrant scroll returns stored vectors without scores.
		for i, p := range byText {
			if len(p.Vector) > 0 {
				byText[i].Score = cosine(vector, p.Vector)
			}
		}
	}
	points := append(byVector, byText...)
	if len(points) == 0 {
		return nil, nil
	}
	if o.Rerank == nil && (!hybrid || o.Weights == nil) {
		if hybrid && o.ThresholdEnabled {
			points = aboveThreshold(points, o.Threshold)
		}
		return points, nil
	}
	// Reconcile before passing document text to a model. The final read
	// checks eligibility again after the remote call.
	points, err := s.Store.VerifiedPoints(ctx, k, points, o.Filter)
	if err != nil || len(points) == 0 {
		return nil, err
	}
	if o.Weights != nil {
		if file != "" {
			return aboveThreshold(points, o.Threshold), nil
		}
		points = slices.DeleteFunc(points, func(p domain.Point) bool { return p.Type == "image" })
		docs := pointTexts(points)
		scores, err := keyword.Similarity(text, docs)
		if err != nil {
			return nil, err
		}
		for i, p := range points {
			points[i].Score = o.Weights.Vector.Weight*p.Score + o.Weights.Keyword.Weight*scores[i]
		}
		return aboveThreshold(points, o.Threshold), nil
	}
	var images *domain.RerankImages
	if k.Multimodal || file != "" || slices.ContainsFunc(points, func(p domain.Point) bool { return p.Type == "image" }) {
		images = &domain.RerankImages{Query: file, Documents: map[int]string{}, KeepWithoutVision: k.Multimodal && o.Method == "semantic_search", Load: func(ctx context.Context, id string) (string, error) { return s.imageData(ctx, k.Tenant, id) }}
		for i, p := range points {
			if p.Type == "image" {
				images.Documents[i] = p.Node
			}
		}
	}
	if file != "" {
		text = file
	}
	result, err := s.rank(ctx, domain.RerankRequest{Caller: caller, Model: o.Rerank, Query: text, Documents: pointTexts(points), Images: images, Threshold: &o.Threshold, TopN: len(points)})
	if err != nil {
		return nil, err
	}
	if result.Unchanged {
		return points, nil
	}
	ranked := make([]domain.Point, 0, len(result.Docs))
	for _, r := range result.Docs {
		p := points[r.Index]
		p.Score = r.Score
		ranked = append(ranked, p)
	}
	return ranked, nil
}

func pointTexts(points []domain.Point) []string {
	docs := make([]string, len(points))
	for i, p := range points {
		docs[i] = p.Content
	}
	return docs
}

func (s *Service) rank(ctx context.Context, q domain.RerankRequest) (domain.Ranking, error) {
	if s.Rank == nil {
		return domain.Ranking{}, domain.ErrRetrieval
	}
	result, err := s.Rank(ctx, q)
	if err != nil {
		return domain.Ranking{}, err
	}
	seen := map[int]bool{}
	out := make([]domain.Score, 0, len(result.Docs))
	for _, row := range result.Docs {
		if row.Index < 0 || row.Index >= len(q.Documents) || seen[row.Index] || math.IsNaN(row.Score) || math.IsInf(row.Score, 0) {
			return domain.Ranking{}, domain.ErrRetrieval
		}
		seen[row.Index] = true
		if q.Threshold == nil || row.Score >= *q.Threshold {
			out = append(out, row)
		}
	}
	result.Docs = out
	return result, nil
}

func aboveThreshold(points []domain.Point, threshold float64) []domain.Point {
	return slices.DeleteFunc(points, func(p domain.Point) bool { return p.Score < threshold })
}

func (s *Service) vectorSearch(ctx context.Context, caller domain.Caller, k domain.Index, query string, attachments, documents []string, o domain.Options) ([]domain.Hit, error) {
	expanded, err := s.Store.VectorDocuments(ctx, k, documents)
	if err != nil {
		return nil, err
	}
	var points []domain.Point
	if query != "" {
		points, err = s.vectorCandidates(ctx, caller, k, expanded, query, "", o)
		if err != nil {
			return nil, err
		}
	}
	for _, file := range attachments {
		images, err := s.vectorCandidates(ctx, caller, k, expanded, "", file, o)
		if err != nil {
			return nil, err
		}
		points = append(points, images...)
	}
	hits, err := s.Store.VectorHits(ctx, k, points, o.Filter)
	if err != nil {
		return nil, err
	}
	return hits[:min(o.TopK, len(hits))], nil
}
