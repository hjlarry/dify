package repo

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Rename(ctx context.Context, a domain.Scope, id, name string) (object, error) {
	if uuid.Validate(id) != nil {
		return nil, domain.ErrDocument
	}
	if err := domain.DocumentName(name); err != nil {
		return nil, err
	}
	var out object
	err := s.change(ctx, a, false, func(q *sqlc.Queries) error {
		r, err := q.RenameDocument(ctx, sqlc.RenameDocumentParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: id, Name: name})
		if err != nil {
			return missing(err, domain.ErrDocument)
		}
		if file := domain.Text(jsonObject([]byte(r.Source))["upload_file_id"]); r.DataSourceType == "upload_file" && uuid.Validate(file) == nil {
			if err = q.RenameDocumentFile(ctx, sqlc.RenameDocumentFileParams{Tenant: a.Tenant, FileID: file, Name: name}); err != nil {
				return err
			}
		}
		if err = refreshMetadata(ctx, q, a, []string{id}); err != nil {
			return err
		}
		rows, err := documentViews(ctx, q, a, []string{id}, false, "")
		if err == nil {
			out = rows[0]
			delete(out, "process_rule_dict")
		}
		return err
	})
	return out, err
}

func batchID() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return "", err
	}
	return time.Now().UTC().Format("20060102150405") + n.Add(n, big.NewInt(100000)).String(), nil
}

func importRule(ctx context.Context, q *sqlc.Queries, a domain.Scope, d domain.DocumentWrite) (string, error) {
	rule := d.Rule
	if rule == nil {
		if d.Original != "" {
			return "", nil
		}
		id, err := q.LatestProcessRuleID(ctx, sqlc.LatestProcessRuleIDParams{Tenant: a.Tenant, Dataset: a.Dataset})
		if !errors.Is(err, pgx.ErrNoRows) {
			return id, err
		}
		rule = domain.DefaultProcessRule(true)
	}
	raw, err := json.Marshal(rule["rules"])
	if err != nil {
		return "", err
	}
	text := string(raw)
	return q.AddProcessRule(ctx, sqlc.AddProcessRuleParams{Dataset: a.Dataset, Actor: a.Account, Mode: domain.Text(rule["mode"]), Rules: &text})
}

func lockSources(ctx context.Context, q *sqlc.Queries, a domain.Scope, sources []domain.DocumentSource) error {
	// A batch can share files with another dataset. Lock shared files in
	// stable order while preserving the caller's document order.
	uploads := map[string]int{}
	var ids []string
	for i, source := range sources {
		if source.Type != "upload_file" {
			continue
		}
		id := domain.Text(source.Info["upload_file_id"])
		if uuid.Validate(id) != nil {
			return domain.ErrFile
		}
		uploads[id] = i
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		f, err := q.OwnDocumentUpload(ctx, sqlc.OwnDocumentUploadParams{Tenant: a.Tenant, Actor: a.Account, FileID: id})
		if err != nil {
			return missing(err, domain.ErrFile)
		}
		sources[uploads[id]].Name = f.Name
	}
	return nil
}

func (s *Store) importDataset(ctx context.Context, q *sqlc.Queries, a domain.Scope, d domain.DocumentWrite) (string, bool, error) {
	config := d.Config
	creating := a.Dataset == ""
	summary := config.Summary["enable"] == true
	if creating {
		name := d.Sources[0].Name
		chars := []rune(name)
		title, desc := string(chars[:min(18, len(chars))])+"...", "useful for when you want to answer queries about the "+name
		config.Name, config.Description = &title, &desc
	} else {
		current, err := dataset(ctx, q, a)
		if err != nil {
			return "", false, err
		}
		summary = jsonObject(current.SummaryIndexSetting)["enable"] == true
		if current.Provider == "external" || current.DocForm != "" && current.DocForm != d.Form {
			return "", false, domain.Invalid("Invalid dataset document form or provider.")
		}
		if technique := value(current.IndexingTechnique); technique != "" {
			modelProvider := value(current.EmbeddingModelProvider)
			if id, err := provider.ParseID(modelProvider); err == nil {
				modelProvider = id.String()
			}
			if technique != d.Technique || technique == "high_quality" && (value(current.EmbeddingModel) != config.Model || modelProvider != config.ModelProvider) {
				return "", false, domain.Invalid("Dataset indexing settings changed. Retry the import.")
			}
			config.Retrieval = nil
		}
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return "", false, err
	}
	if creating {
		a.Dataset, err = q.InsertDataset(ctx, sqlc.InsertDatasetParams{Tenant: a.Tenant, Account: a.Account, Config: raw})
		if err != nil {
			return "", false, err
		}
	}
	source := ""
	if len(d.Sources) > 0 {
		source = d.Sources[0].Type
	}
	if err = q.InitializeKnowledgeSource(ctx, sqlc.InitializeKnowledgeSourceParams{Tenant: a.Tenant, Dataset: a.Dataset, Source: source, Config: raw}); err != nil {
		return "", false, err
	}
	if d.Technique == "high_quality" {
		if err = s.linkCollection(ctx, q, a, config.ModelProvider, config.Model); err != nil {
			return "", false, err
		}
	}
	return a.Dataset, summary, nil
}

func trackOldFiles(previous, next object) {
	var stale []string
	old, _ := previous["_pending_upload_cleanup_ids"].([]any)
	current := domain.Text(next["upload_file_id"])
	for _, item := range append(old, previous["upload_file_id"]) {
		if id := domain.Text(item); id != current && uuid.Validate(id) == nil && !slices.Contains(stale, id) {
			stale = append(stale, id)
		}
	}
	if len(stale) > 0 {
		next["_pending_upload_cleanup_ids"] = stale
	}
}

func importOne(ctx context.Context, q *sqlc.Queries, a domain.Scope, d domain.DocumentWrite, source domain.DocumentSource, item sqlc.ImportDocumentParams) (id, batch string, err error) {
	original := d.Original != ""
	var prev sqlc.LockImportDocumentRow
	if original || source.Type == "upload_file" && (d.Duplicate == nil || *d.Duplicate) {
		prev, err = q.LockImportDocument(ctx, sqlc.LockImportDocumentParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: d.Original, Name: source.Name})
		if err != nil && (original || !errors.Is(err, pgx.ErrNoRows)) {
			return "", "", missing(err, domain.ErrDocument)
		}
	}
	if original {
		if domain.DisplayStatus(prev.IndexingStatus, value(prev.IsPaused), prev.Enabled, prev.Archived) != "available" {
			return "", "", domain.Invalid("Document is not available")
		}
		item.Batch = prev.Batch
		if source.Type == "" {
			source = domain.DocumentSource{Type: prev.DataSourceType, Info: jsonObject([]byte(prev.Source)), Name: prev.Name}
		}
		source.Name = cmp.Or(d.Name, source.Name)
	}
	if prev.ID != "" {
		trackOldFiles(jsonObject([]byte(prev.Source)), source.Info)
	}
	raw, err := json.Marshal(source.Info)
	if err != nil {
		return "", "", err
	}
	info := string(raw)
	item.Name, item.Source, item.Info = source.Name, source.Type, &info
	if prev.ID == "" {
		id, err = q.ImportDocument(ctx, item)
		return id, item.Batch, err
	}
	err = q.ReplaceDocument(ctx, sqlc.ReplaceDocumentParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: prev.ID,
		Name: item.Name, Source: item.Source, Info: item.Info, RuleID: item.RuleID, Batch: item.Batch, Origin: item.Origin, Language: item.Language, Form: item.Form})
	if err == nil {
		err = q.InvalidateDocumentSegments(ctx, sqlc.InvalidateDocumentSegmentsParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: prev.ID})
	}
	return prev.ID, item.Batch, err
}

func (s *Store) Import(ctx context.Context, a domain.Scope, d domain.DocumentWrite) (domain.DocumentBatch, error) {
	var result domain.DocumentBatch
	err := s.change(ctx, a, a.Dataset == "" || d.MaxDocuments > 0, func(q *sqlc.Queries) error {
		if d.MaxDocuments > 0 && d.Original == "" {
			count, err := q.TenantDocumentCount(ctx, a.Tenant)
			if err != nil {
				return err
			}
			if count+int64(len(d.Sources)) > d.MaxDocuments {
				return domain.Invalid("You have reached the limit of your subscription.")
			}
		}
		if d.Input != nil && !d.Input.Text && a.Service() {
			actor, err := q.DocumentOwnerForFile(ctx, sqlc.DocumentOwnerForFileParams{Tenant: a.Tenant, Dataset: a.Dataset})
			if err == nil {
				a.Account = actor
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if err := lockSources(ctx, q, a, d.Sources); err != nil {
			return err
		}
		id, summary, err := s.importDataset(ctx, q, a, d)
		if err != nil {
			return err
		}
		a.Dataset, result.Dataset = id, id
		rule, err := importRule(ctx, q, a, d)
		if err != nil {
			return err
		}
		position, err := q.NextDocumentPosition(ctx, sqlc.NextDocumentPositionParams{Tenant: a.Tenant, Dataset: a.Dataset})
		if err != nil {
			return err
		}
		batch, err := batchID()
		if err != nil {
			return err
		}
		item := sqlc.ImportDocumentParams{Tenant: a.Tenant, Dataset: a.Dataset, Actor: a.Account, Position: position, RuleID: rule,
			Origin: "web", Batch: batch, Form: d.Form, Language: &d.Language, Summary: summary}
		if a.Service() || a.OpenAPI {
			item.Origin = "api"
		}
		if len(d.Sources) == 0 {
			d.Sources = []domain.DocumentSource{{}}
		}
		var kept, ids []string
		if d.Original == "" && d.Sources[0].Type == "notion_import" {
			kept, d.Sources, err = s.selectNotion(ctx, q, a, d.Sources)
			if err != nil {
				return err
			}
		}
		for _, source := range d.Sources {
			document, batch, err := importOne(ctx, q, a, d, source, item)
			if err != nil {
				return err
			}
			result.Batch = batch
			if !slices.Contains(ids, document) {
				ids = append(ids, document)
				item.Position++
			}
		}
		if err = refreshMetadata(ctx, q, a, ids); err != nil {
			return err
		}
		for _, id := range ids {
			if err = queue(ctx, q, a, id, "ingest", nil); err != nil {
				return err
			}
		}
		result.Documents, err = documentViews(ctx, q, a, append(kept, ids...), false, "")
		for _, doc := range result.Documents {
			delete(doc, "process_rule_dict")
		}
		return err
	})
	return result, err
}
