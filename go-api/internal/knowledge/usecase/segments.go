package usecase

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/knowledge/chunk"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"strings"
)

type TokenCounter interface {
	EmbeddingTokens(context.Context, provider.Model, []string) ([]int, error)
}
type Segments interface {
	MutateSegments(context.Context, domain.SegmentRef, domain.SegmentChange) ([]domain.Object, error)
	SegmentParent(context.Context, domain.SegmentRef) (domain.SegmentParent, error)
	Segments(context.Context, domain.SegmentRef, domain.SegmentFilter, bool) (domain.SegmentPage, error)
}

func (s *Service) ListSegments(ctx context.Context, r domain.SegmentRef, f domain.SegmentFilter, children bool) (domain.Object, error) {
	p, err := s.Store.Segments(ctx, r, f, children)
	if err != nil {
		return nil, err
	}
	if !children {
		if err = s.Files.SignContent(ctx, r.Tenant, p.Data); err != nil {
			return nil, err
		}
	}
	if children || !r.Service() {
		return p.Console(), nil
	}
	if r.Segment != "" {
		return domain.Object{"data": p.Data[0], "doc_form": p.Form}, nil
	}
	return domain.Object{"data": p.Data, "doc_form": p.Form, "total": p.Total, "has_more": p.More, "page": p.Page.Page, "limit": p.Limit}, nil
}

func (s *Service) prepareSegments(ctx context.Context, r domain.SegmentRef, change *domain.SegmentChange) error {
	p := change.Parent
	add := change.Kind == "create"
	if add && change.CSV == nil && s.SegmentBatchLimit > 0 && len(change.Inputs) > s.SegmentBatchLimit {
		return domain.Invalid("Too many segments in one request.")
	}
	var texts []string
	for i := range change.Inputs {
		item := &change.Inputs[i]
		if err := item.Validate(p.Form, add, s.Files.Limits.Attachments); err != nil {
			return err
		}
		if !add && item.Enabled != nil && !*item.Enabled {
			if item.Content != nil || item.Answer != nil || item.Keywords != nil || item.Regenerate || item.Attachments != nil || item.Summary != nil {
				return domain.Invalid("Enabled cannot be updated together with segment content")
			}
			continue
		}
		if p.Technique != "high_quality" || item.Content == nil && item.Answer == nil && !item.Regenerate {
			continue
		}
		var content, answer string
		if !add {
			old, err := s.Store.Segments(ctx, r, domain.SegmentFilter{}, false)
			if err != nil {
				return err
			}
			row := old.Data[0]
			content = domain.Text(row["content"])
			if previous, ok := row["answer"].(*string); ok && previous != nil {
				answer = *previous
			}
			change.PreviousHash = domain.TextHash(content + "\x00" + answer)
		}
		if item.Content != nil {
			content = *item.Content
		}
		if item.Answer != nil {
			answer = *item.Answer
		}
		if !add && p.Form == "qa_model" {
			content += answer
		}
		texts = append(texts, content)
	}
	if p.Technique != "high_quality" {
		return nil
	}
	model, err := s.model(ctx, r.Scope, "text-embedding", p.Provider, p.Model)
	if err != nil {
		return err
	}
	if len(texts) > 0 && p.Form == "hierarchical_model" && (add || change.Inputs[0].Regenerate) {
		d, e := s.Store.ReadIndexSource(ctx, r.Scope, r.Document, "")
		if e != nil {
			return e
		}
		if d.RuleID != p.RuleID {
			return domain.ErrIndexChanged
		}
		for _, text := range texts {
			children, e := chunk.Children(ctx, text, d.Rule, s.SegmentLimit)
			if e != nil {
				return e
			}
			change.Automatic = append(change.Automatic, children)
		}
	}
	if len(texts) > 0 {
		if s.TokenCounter == nil {
			return domain.Invalid("Embedding token counter unavailable.")
		}
		tokens, err := s.TokenCounter.EmbeddingTokens(ctx, model, texts)
		if err != nil {
			return err
		}
		if len(tokens) != len(change.Inputs) {
			return provider.ErrProtocol
		}
		for i, n := range tokens {
			if n < 0 || n > 1<<31-1 {
				return provider.ErrProtocol
			}
			change.Inputs[i].Tokens = n
		}
	}
	return nil
}

func (s *Service) ChangeSegments(ctx context.Context, r domain.SegmentRef, c domain.SegmentChange) (domain.Object, error) {
	parent, err := s.Store.SegmentParent(ctx, r)
	if err != nil {
		return nil, err
	}
	c.Parent = parent
	if err = parent.Writable(r.Service() && c.Kind == "create"); err != nil {
		return nil, err
	}
	children := strings.HasPrefix(c.Kind, "child-")
	switch c.Kind {
	case "create", "update":
		if len(c.Inputs) == 0 || c.Kind == "update" && len(c.Inputs) != 1 {
			return nil, domain.Invalid("Segments are required.")
		}
	case "enable", "disable", "delete":
		if r.Segment != "" {
			c.IDs = []string{r.Segment}
		}
		if c.IDs, err = domain.UniqueIDs(c.IDs); err != nil {
			return nil, err
		}
	case "child-create", "child-update", "child-delete", "child-replace":
		for _, ch := range c.Children {
			if strings.TrimSpace(ch.Content) == "" || strings.ContainsRune(ch.Content, 0) {
				return nil, domain.Invalid("Content is empty")
			}
		}
	default:
		return nil, domain.InvalidAction("Invalid segment action.")
	}
	if c.Kind != "delete" && c.Kind != "disable" {
		if err = s.prepareSegments(ctx, r, &c); err != nil {
			return nil, err
		}
	}
	rows, err := s.Store.MutateSegments(ctx, r, c)
	if err != nil {
		return nil, err
	}
	if !children {
		if err = s.Files.SignContent(ctx, r.Tenant, rows); err != nil {
			return nil, err
		}
	}
	switch c.Kind {
	case "enable", "disable":
		return domain.Object{"result": "success"}, nil
	case "delete", "child-delete":
		return nil, nil
	case "child-replace":
		return domain.Object{"data": rows}, nil
	case "child-create", "child-update":
		if len(rows) != 1 {
			return nil, domain.ErrChild
		}
		return domain.Object{"data": rows[0]}, nil
	}
	if c.Kind == "create" && r.Service() {
		return domain.Object{"data": rows, "doc_form": parent.Form}, nil
	}
	if len(rows) == 0 {
		return nil, domain.ErrSegment
	}
	return domain.Object{"data": rows[0], "doc_form": parent.Form}, nil
}
