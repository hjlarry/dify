package usecase

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type Documents interface {
	GenerateSummary(context.Context, domain.Scope, []string) error
	SummaryStatus(context.Context, domain.Scope, string) (domain.Object, error)
	AutoDisabled(context.Context, domain.Scope) ([]string, error)
	TypedMetadata(context.Context, domain.Scope, string, domain.TypedMetadata) error
	ChangeDocuments(context.Context, domain.Scope, domain.DocumentAction) error
	Import(context.Context, domain.Scope, domain.DocumentWrite) (domain.DocumentBatch, error)
	Rename(context.Context, domain.Scope, string, string) (domain.Object, error)
	DocumentDataset(context.Context, string, string) (string, error)
	ProcessRule(context.Context, domain.Scope) (domain.Object, error)
	Documents(context.Context, domain.Scope, domain.DocumentFilter) (domain.Page, error)
	Document(context.Context, domain.Scope, string, string) (domain.Object, error)
	Progress(context.Context, domain.Scope, string, string) ([]domain.Object, error)
}

func (s *Service) Rule(ctx context.Context, a domain.Scope, id string) (domain.Object, error) {
	rule := domain.DefaultProcessRule(false)
	if id != "" {
		dataset, err := s.Store.DocumentDataset(ctx, a.Tenant, id)
		if err != nil {
			return nil, err
		}
		if a, err = s.Console(ctx, dataset, "dataset_readonly", false); err != nil {
			return nil, err
		}
		if rule, err = s.Store.ProcessRule(ctx, a); err != nil {
			return nil, err
		}
	}
	rule["limits"] = domain.Object{"indexing_max_segmentation_tokens_length": s.SegmentLimit}
	return rule, nil
}

func (s *Service) SourceFile(ctx context.Context, a domain.Scope, id string) (domain.Upload, error) {
	doc, err := s.Store.Document(ctx, a, id, "")
	if err != nil {
		return domain.Upload{}, err
	}
	file := domain.Child(domain.Child(doc["data_source_detail_dict"])["upload_file"])
	if doc["data_source_type"] != "upload_file" || domain.Text(file["id"]) == "" {
		return domain.Upload{}, domain.ErrDocument
	}
	return s.Files.Store.Upload(ctx, a.Tenant, domain.Text(file["id"]))
}

func archiveName(filename string, seen map[string]bool) string {
	name := strings.ReplaceAll(strings.TrimSpace(path.Base(filename)), "\\", "_")
	if name == "" || name == "." || name == ".." || name == "/" {
		name = "file"
	}
	ext := path.Ext(name)
	if ext == name {
		ext = ""
	}
	for i, base := 1, strings.TrimSuffix(name, ext); seen[name]; i++ {
		name = fmt.Sprintf("%s (%d)%s", base, i, ext)
	}
	seen[name] = true

	return name
}

func (s *Service) Archive(ctx context.Context, a domain.Scope, ids []string, w io.Writer) error {
	if len(ids) == 0 || len(ids) > 100 {
		return domain.Invalid("Expect 1 to 100 document IDs.")
	}
	files := make([]domain.Upload, len(ids))
	for i, id := range ids {
		f, err := s.SourceFile(ctx, a, id)
		if err != nil {
			return err
		}
		files[i] = f
	}
	archive := zip.NewWriter(w)
	seen := map[string]bool{}
	for _, f := range files {
		name := archiveName(f.Name, seen)
		b, err := s.Files.Bytes(ctx, f)
		if err != nil {
			return err
		}
		entry, err := archive.Create(name)
		if err != nil {
			return err
		}
		if _, err = entry.Write(b); err != nil {
			return err
		}
	}
	return archive.Close()
}

func (s *Service) AutoDisabled(ctx context.Context, a domain.Scope) (domain.Object, error) {
	ids := []string{}
	if s.Auth.Config.BillingEnabled {
		sub, err := s.Auth.SaaS.Subscription(ctx, a.Tenant, false)
		if err != nil {
			return nil, err
		}
		if sub.BillingEnabled && sub.Plan != "sandbox" {
			if ids, err = s.Store.AutoDisabled(ctx, a); err != nil {
				return nil, err
			}
		}
	}
	return domain.Object{"document_ids": ids, "count": len(ids)}, nil
}
