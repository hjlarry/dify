package repo

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type FileUsage struct {
	Source   string `json:"src"`
	RecordID string `json:"record_id"`
	FileID   string `json:"file_id"`
	Key      string `json:"key"`
}

type FileUsageReport struct {
	Total  int64       `json:"total"`
	Offset int64       `json:"offset"`
	Limit  int64       `json:"limit"`
	Usages []FileUsage `json:"usages"`
}

func (s *Store) FileUsage(ctx context.Context, id, key, src string, offset, limit int64) (report FileUsageReport, missing string, err error) {
	if id != "" {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed.String() != id {
			return report, fmt.Sprintf("File ID %s not found in base tables", id), nil
		}
	}
	q := sqlc.New(s.Pool)
	if id != "" || key != "" {
		found, err := q.FileUsageFilters(ctx, sqlc.FileUsageFiltersParams{FileID: id, ObjectKey: key})
		if err != nil {
			return report, "", err
		}
		if id != "" && !found.FoundID {
			return report, fmt.Sprintf("File ID %s not found in base tables", id), nil
		}
		if key != "" && !found.FoundKey {
			return report, fmt.Sprintf("Key %s not found in base tables", key), nil
		}
	}
	result, err := q.FileUsageReport(ctx, sqlc.FileUsageReportParams{FileID: id, ObjectKey: key, SourcePattern: cmp.Or(src, "%"), PageOffset: offset, PageSize: limit})
	if err != nil {
		return report, "", err
	}
	report.Total, report.Limit, report.Offset = result.Total, limit, offset
	err = json.Unmarshal(result.Items, &report.Usages)
	return report, "", err
}
