package repo

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"reflect"
	"time"
)

func (s *Store) cacheKey(key string) string {
	if s.Prefix == "" {
		return key
	}
	return s.Prefix + ":" + key
}
func (s *Store) CrawlStarted(ctx context.Context, r domain.CrawlRef) float64 {
	if s.Cache == nil {
		return 0
	}
	n, _ := s.Cache.Get(ctx, s.cacheKey(r.TimerKey())).Float64()
	return n
}
func (s *Store) MarkCrawl(ctx context.Context, r domain.CrawlRef, t time.Time) {
	if s.Cache != nil {
		_ = s.Cache.Set(ctx, s.cacheKey(r.TimerKey()), float64(t.UnixMicro())/1e6, 24*time.Hour).Err()
	}
}

func (s *Store) SyncSources(ctx context.Context, a domain.Scope, id, kind string, expected domain.Object) error {
	if id != "" && uuid.Validate(id) != nil || id == "" && kind != "notion_import" {
		return domain.ErrDocument
	}
	return s.change(ctx, a, false, func(q *sqlc.Queries) error {
		rows, err := q.LockSyncSources(ctx, sqlc.LockSyncSourcesParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: id})
		if err != nil {
			return err
		}
		if id != "" && len(rows) == 0 {
			return domain.ErrDocument
		}
		for _, row := range rows {
			if row.DataSourceType != kind {
				return domain.Invalid("Document is not notion type")
			}
			if row.Archived {
				return domain.ErrArchived
			}
			if row.Syncing {
				if kind == "website_crawl" {
					return domain.InvalidAction("Document is being synced, please try again later.")
				}
				continue
			}
			info := jsonObject([]byte(row.Source))
			if info == nil {
				return domain.Invalid("Invalid stored data source.")
			}
			clear := false
			switch kind {
			case "website_crawl":
				for _, key := range []string{"provider", "provider_instance_id", "job_id", "url", "mode", "only_main_content"} {
					if !reflect.DeepEqual(info[key], expected[key]) {
						return domain.InvalidAction("Website source changed. Retry the sync.")
					}
				}
				info["mode"] = "scrape"
			case "notion_import":
				const marker = "_notion_sync_recoverable_index"
				if row.CompletedAt.Valid && (row.IndexingStatus == "completed" || row.IndexingStatus == "waiting" && info[marker] == true) {
					info[marker] = true
				} else {
					delete(info, marker)
					clear = true
				}
			default:
				return domain.ErrDocument
			}
			data, err := json.Marshal(info)
			if err != nil {
				return err
			}
			if err = q.StartDocumentSync(ctx, sqlc.StartDocumentSyncParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: row.ID, Info: string(data), ClearCompleted: clear}); err != nil {
				return err
			}
			if err = queue(ctx, q, a, row.ID, "ingest", object{"sync": kind}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) ReadIndexSource(ctx context.Context, a domain.Scope, doc, batch string) (domain.IndexSource, error) {
	if doc != "" && uuid.Validate(doc) != nil || doc == "" && batch == "" {
		return domain.IndexSource{}, domain.ErrDocument
	}
	return readIndexSource(ctx, sqlc.New(s.Pool), a, doc, batch)
}
func readIndexSource(ctx context.Context, q *sqlc.Queries, a domain.Scope, doc, batch string) (domain.IndexSource, error) {
	r, err := q.ReadIndexSource(ctx, sqlc.ReadIndexSourceParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: doc, Batch: batch})
	if err != nil {
		return domain.IndexSource{}, missing(err, domain.ErrDocument)
	}
	info := domain.IndexSource{Document: r.ID, Actor: r.Actor, Batch: r.Batch, Status: r.IndexingStatus, RuleID: r.RuleID,
		Enabled: r.Enabled, Archived: r.Archived, Paused: r.Paused, Completed: r.CompletedAt.Valid, NeedSummary: r.NeedSummary,
		Form: r.DocForm, Language: r.Language, Technique: r.Technique, Model: r.Model, ModelProvider: r.ModelProvider,
		Source:  domain.DocumentSource{Type: r.DataSourceType, Info: jsonObject([]byte(r.Source))},
		Summary: jsonObject(r.SummaryIndexSetting)}
	if r.RuleID == "" {
		info.Rule = object{"mode": "automatic", "rules": object{}}
	} else if r.RuleMode != "" {
		info.Rule = object{"mode": r.RuleMode, "rules": jsonObject([]byte(r.RuleData))}
	}
	return info, nil
}
