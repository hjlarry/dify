package usecase

import (
	"context"
	"fmt"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type LegacyMetadataStore interface {
	LegacyMetadataPage(context.Context, string) ([]domain.Scope, error)
	RestoreLegacyMetadata(context.Context, domain.Scope, []string) (int64, int64, error)
}

type MetadataMigrationResult struct {
	Datasets         int
	Fields, Bindings int64
}

func MigrateLegacyMetadata(ctx context.Context, s LegacyMetadataStore) (out MetadataMigrationResult, err error) {
	var builtins []string
	for _, field := range domain.BuiltinMetadata() {
		builtins = append(builtins, field["name"].(string))
	}
	after := ""
	for {
		rows, err := s.LegacyMetadataPage(ctx, after)
		if err != nil || len(rows) == 0 {
			return out, err
		}
		for _, a := range rows {
			fields, bindings, err := s.RestoreLegacyMetadata(ctx, a, builtins)
			if err != nil {
				return out, fmt.Errorf("restore metadata for dataset %s: %w", a.Dataset, err)
			}
			after = a.Dataset
			out.Datasets++
			out.Fields += fields
			out.Bindings += bindings
		}
	}
}
