package repo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func readEvidence(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(v)
}

func (s *Store) ControlStatus(ctx context.Context, tenant string) (control.Status, error) {
	return controlStatus(ctx, sqlc.New(s.Pool), tenant)
}
func controlStatus(ctx context.Context, q *sqlc.Queries, tenant string) (control.Status, error) {
	row, err := q.ControlStatus(ctx, tenant)
	if err != nil {
		return nil, missing(err, errors.New("KnowledgeFS workspace cutover ledger not found"))
	}
	var ledger control.Record
	if err := readEvidence(row.Ledger, &ledger); err != nil {
		return nil, err
	}
	var issues, quarantine, diffs, observations []control.Record
	for _, pair := range []struct {
		raw []byte
		dst *[]control.Record
	}{
		{row.Issues, &issues}, {row.Quarantine, &quarantine}, {row.Diffs, &diffs}, {row.Observations, &observations},
	} {
		if err := readEvidence(pair.raw, pair.dst); err != nil {
			return nil, err
		}
	}
	return control.BuildStatus(ledger, issues, quarantine, diffs, observations)
}
