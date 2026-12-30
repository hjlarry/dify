package usecase

import (
	"bytes"
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
)

// ImportDSL applies the workspace OpenAPI contract. Check the target before a
// remote fetch, then let the repository recheck it under lock at write time,
// including after the user confirms a pending import.
func (s *Service) ImportDSL(ctx context.Context, sc domain.Scope, in Source, expected *string) (domain.ImportResult, []domain.GraphIssue, error) {
	result := domain.NewImport("")
	var draft *domain.WorkflowDocument
	var mode string
	if in.Target != "" {
		target := sc
		target.App = in.Target
		var err error
		mode, err = s.importTargetMode(ctx, target)
		if err != nil {
			return result, nil, err
		}
		if mode == "workflow" || mode == "advanced-chat" {
			doc, err := s.Apps.Export(ctx, target, "", false)
			if err != nil && !errors.Is(err, domain.ErrNoDraft) {
				return result, nil, err
			}
			draft = doc.Workflow
		}
	}
	if err := draft.RequireDraft(expected); err != nil {
		return result, nil, err
	}
	raw := []byte(in.YAML)
	if in.Mode == "yaml-url" {
		var data bytes.Buffer
		_, err := s.Remote.Download(ctx, in.URL, &data, dsl.MaxSize)
		if err != nil {
			return result.Failed(err.Error()), nil, nil
		}
		raw = data.Bytes()
	}
	var data map[string]any
	if err := dsl.Decode(raw, &data); err != nil {
		return result.Failed(err.Error()), nil, nil
	}
	if issues := domain.PrepareWorkflowImport(data, mode, draft); len(issues) > 0 {
		return result, issues, nil
	}
	prepared, err := dsl.Encode(data)
	if err != nil {
		return result.Failed(err.Error()), nil, nil
	}
	pending := domain.PendingImport{ImportOptions: in.ImportOptions, DraftHash: expected, Content: string(prepared)}
	result, err = s.apply(ctx, sc, pending, result, false, nil)
	return result, nil, err
}
