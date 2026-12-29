package repo

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"strconv"
	"strings"
)

func timestamp(t pgtype.Timestamp) any {
	if t.Valid {
		return t.Time.Unix()
	}
	return nil
}
func decimalTime(t pgtype.Timestamp) string {
	s := strconv.FormatFloat(float64(t.Time.UnixMicro())/1e6, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

func (s *Store) DocumentDataset(ctx context.Context, tenant, id string) (string, error) {
	if uuid.Validate(id) != nil {
		return "", domain.ErrDocument
	}
	id, err := sqlc.New(s.Pool).DocumentDataset(ctx, sqlc.DocumentDatasetParams{Tenant: tenant, Document: id})
	return id, missing(err, domain.ErrDocument)
}

func latestRule(ctx context.Context, q *sqlc.Queries, a domain.Scope) (object, error) {
	r, err := q.LatestProcessRule(ctx, sqlc.LatestProcessRuleParams{Tenant: a.Tenant, Dataset: a.Dataset})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DefaultProcessRule(false), nil
	}
	if err != nil {
		return nil, err
	}
	return object{"mode": r.Mode, "rules": jsonObject([]byte(r.Rules))}, nil
}
func (s *Store) ProcessRule(ctx context.Context, a domain.Scope) (object, error) {
	return latestRule(ctx, sqlc.New(s.Pool), a)
}

func docMetadata(r sqlc.DocumentViewsRow) ([]object, error) {
	var fields []object
	if err := json.Unmarshal(r.Metadata, &fields); err != nil {
		return nil, err
	}
	if r.BuiltInFieldEnabled {
		source := map[string]string{"upload_file": "file_upload", "website_crawl": "website", "notion_import": "notion", "local_file": "file_upload"}
		values := object{"document_name": r.Name, "uploader": nullable(r.Uploader), "source": source[r.DataSourceType], "upload_date": decimalTime(r.CreatedAt), "last_update_date": decimalTime(r.UpdatedAt)}
		for _, field := range domain.BuiltinMetadata() {
			field["value"] = values[domain.Text(field["name"])]
			fields = append(fields, field)
		}
	}
	return fields, nil
}

func documentSources(ctx context.Context, q *sqlc.Queries, a domain.Scope, rows []sqlc.DocumentViewsRow) ([]object, map[string]object, error) {
	var ids []string
	sources := make([]object, len(rows))
	for i, r := range rows {
		info := jsonObject([]byte(r.Source))
		delete(info, "_pending_upload_cleanup_ids")
		delete(info, "_notion_sync_recoverable_index")
		sources[i] = info
		if id := domain.Text(info["upload_file_id"]); r.DataSourceType == "upload_file" && uuid.Validate(id) == nil {
			ids = append(ids, id)
		}
	}
	files := map[string]object{}
	if len(ids) > 0 {
		uploads, err := q.DocumentFiles(ctx, sqlc.DocumentFilesParams{Tenant: a.Tenant, Ids: ids})
		if err != nil {
			return nil, nil, err
		}
		for _, f := range uploads {
			files[f.ID] = object{"id": f.ID, "name": f.Name, "size": f.Size, "extension": f.Extension, "mime_type": f.MimeType, "created_by": f.Actor, "created_at": float64(f.CreatedAt.Time.UnixMicro()) / 1e6}
		}
	}
	return sources, files, nil
}

func documentViews(ctx context.Context, q *sqlc.Queries, a domain.Scope, ids []string, fetch bool, detail string) ([]object, error) {
	if len(ids) == 0 {
		return []object{}, nil
	}
	rows, err := q.DocumentViews(ctx, sqlc.DocumentViewsParams{Tenant: a.Tenant, Dataset: a.Dataset, Ids: ids})
	if err != nil {
		return nil, err
	}
	if len(rows) != len(ids) {
		return nil, domain.ErrDocument
	}
	var latest object
	if !a.OpenAPI && detail != "" && detail != "only" {
		if latest, err = latestRule(ctx, q, a); err != nil {
			return nil, err
		}
	}
	sources, files, err := documentSources(ctx, q, a, rows)
	if err != nil {
		return nil, err
	}
	out := make([]object, len(rows))
	for i, r := range rows {
		fields, err := docMetadata(r)
		if err != nil {
			return nil, err
		}
		var metadata any = fields
		if detail != "" && len(fields) == 0 {
			metadata = nil
		}
		if detail == "only" {
			out[i] = object{"id": r.ID, "doc_type": r.DocType, "doc_metadata": metadata}
			continue
		}
		info := sources[i]
		source := object{}
		if r.DataSourceType == "upload_file" {
			if file := files[domain.Text(info["upload_file_id"])]; file != nil {
				source["upload_file"] = file
			}
		} else if r.DataSourceType == "notion_import" || r.DataSourceType == "website_crawl" {
			source = info
		}
		var rule object
		if r.RuleMode != "" {
			rule = object{"mode": r.RuleMode, "rules": jsonObject([]byte(r.RuleData))}
		}
		status := domain.DisplayStatus(r.IndexingStatus, value(r.IsPaused), r.Enabled, r.Archived)
		row := object{"id": r.ID, "position": r.Position, "name": r.Name, "data_source_type": r.DataSourceType, "data_source_info": info,
			"data_source_detail_dict": source, "dataset_process_rule_id": nullable(r.RuleID), "created_from": r.CreatedFrom, "created_by": r.Actor, "created_at": timestamp(r.CreatedAt),
			"tokens": r.Tokens, "indexing_status": r.IndexingStatus, "error": r.Error, "enabled": r.Enabled, "disabled_at": timestamp(r.DisabledAt), "disabled_by": nullable(r.DisabledBy),
			"archived": r.Archived, "display_status": nullable(status), "hit_count": r.Hits, "doc_form": r.DocForm, "doc_metadata": metadata,
			"summary_index_status": nil, "need_summary": value(r.NeedSummary)}
		if a.OpenAPI {
			row["doc_language"] = r.DocLanguage
			row["updated_at"], row["completed_at"] = timestamp(r.UpdatedAt), timestamp(r.CompletedAt)
			if rule != nil {
				rule["dataset_id"], rule["id"] = a.Dataset, r.RuleID
				row["document_process_rule"] = rule
			}
			out[i] = row
			continue
		}
		if r.Summarizing {
			row["summary_index_status"] = "SUMMARIZING"
		}
		if detail == "" {
			row["word_count"] = r.WordCount
			if !a.Service() {
				row["process_rule_dict"] = domain.ProcessRuleView(rule)
				if fetch {
					row["total_segments"], row["completed_segments"] = r.Segments, r.Completed
				}
			}
		} else {
			row["updated_at"], row["completed_at"], row["indexing_latency"] = timestamp(r.UpdatedAt), timestamp(r.CompletedAt), r.IndexingLatency
			row["segment_count"], row["average_segment_length"] = r.Segments, int64(value(r.WordCount))/max(1, r.Segments)
			row["doc_type"], row["doc_language"] = r.DocType, r.DocLanguage
			if detail == "without" {
				delete(row, "doc_type")
				delete(row, "doc_metadata")
			}
			if a.Service() {
				row["data_source_info"] = source
				delete(row, "data_source_detail_dict")
				if rule == nil {
					rule = object{}
				}
				row["dataset_process_rule"], row["document_process_rule"] = latest, rule
			} else {
				delete(row, "summary_index_status")
				row["dataset_process_rule"], row["document_process_rule"] = domain.ProcessRuleView(latest), domain.ProcessRuleView(rule)
			}
		}
		out[i] = row
	}
	return out, nil
}

func (s *Store) Documents(ctx context.Context, a domain.Scope, f domain.DocumentFilter) (domain.Page, error) {
	var page domain.Page
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		ids, err := q.DocumentPage(ctx, sqlc.DocumentPageParams{Tenant: a.Tenant, Dataset: a.Dataset, Status: f.Status, Keyword: f.Keyword, Ascending: f.Sort == "hit_count" || f.Sort == "created_at", ByHits: strings.TrimPrefix(f.Sort, "-") == "hit_count", PageSize: int32(f.Limit), StartAt: f.Offset()})
		if err != nil {
			return err
		}
		views, err := documentViews(ctx, q, a, ids.Results, f.Fetch, "")
		if err == nil {
			page = f.Result(ids.Total, views)
		}
		return err
	})
	return page, err
}
func (s *Store) Document(ctx context.Context, a domain.Scope, id, detail string) (object, error) {
	if uuid.Validate(id) != nil {
		return nil, domain.ErrDocument
	}
	rows, err := documentViews(ctx, sqlc.New(s.Pool), a, []string{id}, false, detail)
	if err != nil {
		return nil, err
	}
	return rows[0], nil
}
func (s *Store) Progress(ctx context.Context, a domain.Scope, id, batch string) ([]object, error) {
	if id != "" && uuid.Validate(id) != nil {
		return nil, domain.ErrDocument
	}
	rows, err := sqlc.New(s.Pool).DocumentProgress(ctx, sqlc.DocumentProgressParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: id, Batch: batch})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 && (batch != "" || id != "") {
		return nil, domain.ErrDocument
	}
	out := make([]object, 0, len(rows))
	for _, r := range rows {
		if a.OpenAPI {
			out = append(out, object{"id": r.ID, "display_status": domain.DisplayStatus(r.IndexingStatus, value(r.IsPaused), r.Enabled, r.Archived), "error": nullable(value(r.Error)),
				"total_segments": r.Total, "completed_segments": r.Completed})
			continue
		}
		status := r.IndexingStatus
		if (id != "" || batch != "") && value(r.IsPaused) {
			status = "paused"
		}
		code, estimated, limit := domain.VectorErrorFields(value(r.Error))
		out = append(out, object{"id": r.ID, "indexing_status": status, "error": r.Error, "error_code": code, "estimated_vector_space_mb": estimated, "vector_space_limit_mb": limit,
			"processing_started_at": timestamp(r.ProcessingStartedAt), "parsing_completed_at": timestamp(r.ParsingCompletedAt),
			"cleaning_completed_at": timestamp(r.CleaningCompletedAt), "splitting_completed_at": timestamp(r.SplittingCompletedAt),
			"completed_at": timestamp(r.CompletedAt), "paused_at": timestamp(r.PausedAt), "stopped_at": timestamp(r.StoppedAt),
			"total_segments": r.Total, "completed_segments": r.Completed})
	}
	return out, nil
}
