package workflow

import (
	"context"
	"crypto/rand"
	"encoding/base64"

	files "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func (s *Service) IssueFormUpload(ctx context.Context, link string) (domain.FormRecord, string, error) {
	forms := s.FormService()
	if forms == nil {
		return domain.FormRecord{}, "", domain.ErrNoForm
	}
	f, r, err := forms.ActiveLink(ctx, link)
	if err != nil {
		return f, "", err
	}
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return f, "", err
	}
	token := "hitl_upload_" + base64.RawURLEncoding.EncodeToString(raw)
	if err = s.Runs.IssueFormUpload(ctx, f, r, token); err != nil {
		return f, "", err
	}
	return f, token, nil
}
func (s *Service) ResolveFormUpload(ctx context.Context, token string) (files.FormUpload, error) {
	forms := s.FormService()
	if forms == nil || len(token) > 255 {
		return files.FormUpload{}, files.ErrFormUpload
	}
	return s.Runs.ResolveFormUpload(ctx, token, forms.Timeout())
}
func (s *Service) AttachFormFile(ctx context.Context, token string, g files.FormUpload, id string) error {
	forms := s.FormService()
	if forms == nil {
		return files.ErrFormUpload
	}
	return s.Runs.AttachFormFile(ctx, token, g, id, forms.Timeout())
}

func (s *Service) FormFileResolver(f domain.FormRecord, r domain.Recipient) nodes.InputFileResolver {
	return func(ctx context.Context, ref engine.Fields, _ bool) (engine.File, error) {
		id, _ := ref["upload_file_id"].(string)
		method, _ := ref["transfer_method"].(string)
		if id == "" {
			id, _ = ref["related_id"].(string)
		}
		owner, err := s.Runs.FormFileOwner(ctx, f, r, id, method)
		if err != nil {
			return engine.File{}, err
		}
		// Resolve only the bound object; ignore browser-supplied URLs, media type
		// and alternate identifiers even when they accompany a valid reference.
		return s.files(domain.Job{Execution: domain.Execution{Owner: owner, Origin: "web-app"}}).Resolve(ctx, engine.Fields{"upload_file_id": id, "transfer_method": method}, false)
	}
}
