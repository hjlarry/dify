package usecase

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/knowledge/chunk"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) extractSource(ctx context.Context, a domain.Scope, source domain.DocumentSource, stored bool) (string, error) {
	info := source.Info
	switch source.Type {
	case "upload_file":
		u, err := s.Files.Store.Upload(ctx, a.Tenant, domain.Text(info["upload_file_id"]))
		if err != nil {
			return "", err
		}
		return s.Files.Extract(ctx, u)
	case "website_crawl":
		p, err := s.WebsitePage(ctx, a.Tenant, info)
		if err != nil {
			return "", err
		}
		if p.Markdown == nil {
			return "", nil
		}
		return *p.Markdown, nil
	case "notion_import":
		if !stored {
			return s.PreviewNotion(ctx, a, domain.Text(info["credential_id"]), domain.Text(info["notion_page_id"]), domain.Text(info["type"]))
		}
		return s.NotionText(ctx, a.Tenant, info)
	default:
		return "", domain.Invalid("Data source type not support")
	}
}

func (s *Service) NewEstimate(ctx context.Context, a domain.Scope, e domain.Estimate, notion bool) (domain.Object, error) {
	sources, err := e.NewSources(notion)
	if err != nil {
		return nil, err
	}
	var ds domain.Object
	if a.Dataset != "" {
		ds, err = s.Store.Dataset(ctx, a)
		if err != nil {
			return nil, err
		}
		if ds["indexing_technique"] == "high_quality" {
			e.Technique = "high_quality"
		}
	}
	if s.Auth.Config.Edition == "CLOUD" && len(sources) > s.Files.Limits.Batch {
		return nil, domain.ErrEstimate
	}
	if err = s.authorizeSources(ctx, a, sources); err != nil {
		return nil, err
	}
	config := domain.IndexSource{Technique: e.Technique, Model: domain.Text(ds["embedding_model"]), ModelProvider: domain.Text(ds["embedding_model_provider"]),
		Form: e.Form, Language: e.Language, Rule: e.Rule}
	return s.estimate(ctx, a, sources, config, notion)
}

func (s *Service) ExistingEstimate(ctx context.Context, a domain.Scope, doc, batch string) (domain.Object, error) {
	config, err := s.Store.ReadIndexSource(ctx, a, doc, batch)
	if err != nil {
		return nil, err
	}
	if config.Status == "completed" || config.Status == "error" {
		return nil, domain.ErrAlreadyProcessed
	}
	if config.Rule == nil {
		return nil, domain.ErrDocument
	}
	return s.estimate(ctx, a, []domain.DocumentSource{config.Source}, config, false)
}

func (s *Service) estimate(ctx context.Context, a domain.Scope, sources []domain.DocumentSource, config domain.IndexSource, notion bool) (domain.Object, error) {
	if config.Technique == "high_quality" && len(sources) > 0 {
		if _, err := s.model(ctx, a, "text-embedding", config.ModelProvider, config.Model); err != nil {
			return nil, domain.ErrEstimateProvider
		}
	}
	rules, err := domain.DecodeRules(config.Rule["rules"])
	if err != nil {
		return nil, domain.ErrEstimate
	}
	total := 0
	preview := []domain.Object{}
	qa := []Question{}
	for _, source := range sources {
		text, err := s.extractSource(ctx, a, source, config.Document != "")
		if err != nil {
			if errors.Is(err, domain.ErrFile) || errors.Is(err, domain.ErrNotionCredential) {
				return nil, err
			}
			return nil, domain.ErrEstimate
		}
		units, err := chunk.Split(ctx, text, config.Form, config.Rule, s.SegmentLimit)
		if err != nil {
			return nil, domain.ErrEstimate
		}
		if config.Form == "qa_model" {
			if len(units) == 0 {
				continue
			}
			pairs, err := s.questions(ctx, a, units[0].Content, config.Language)
			if err != nil {
				return nil, domain.ErrEstimate
			}
			total += 20 * len(pairs)
			qa = append(qa, pairs[:min(10-len(qa), len(pairs))]...)
			continue
		}
		total += len(units)
		for _, unit := range units {
			if len(preview) >= 10 {
				break
			}
			row := domain.Object{"content": unit.Content}
			if len(unit.Children) > 0 {
				children := unit.Children
				if rules.Parent == "full-doc" && len(children) > s.ChildPreviewLimit {
					children = children[:s.ChildPreviewLimit]
				}
				row["child_chunks"] = children
			}
			if notion {
				if row["child_chunks"] == nil {
					row["child_chunks"] = nil
				}
				row["summary"] = nil
			}
			preview = append(preview, row)
		}
	}
	if summary := domain.Child(config.Rule["summary_index_setting"]); summary["enable"] == true {
		for _, row := range preview {
			text, err := s.summarize(ctx, a, domain.Text(row["content"]), config.Language, summary)
			if err != nil {
				return nil, domain.ErrEstimate
			}
			row["summary"] = text
		}
	}
	out := domain.Object{"total_segments": total, "preview": preview}
	if notion {
		out["qa_preview"] = nil
	} else {
		out["tokens"] = 0
		out["total_price"] = 0
		out["currency"] = "USD"
	}
	if config.Form == "qa_model" {
		out["qa_preview"] = qa
	}
	return out, nil
}
