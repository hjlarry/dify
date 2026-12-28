package repo

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func fields(ctx context.Context, q *sqlc.Queries, a domain.Scope) ([]sqlc.DatasetMetadataFieldsRow, error) {
	return q.DatasetMetadataFields(ctx, sqlc.DatasetMetadataFieldsParams{Tenant: a.Tenant, Dataset: a.Dataset})
}

func (s *Store) Metadata(ctx context.Context, a domain.Scope) (object, error) {
	q := sqlc.New(s.Pool)
	enabled, err := q.MetadataEnabled(ctx, sqlc.MetadataEnabledParams{Tenant: a.Tenant, Dataset: a.Dataset})
	if err != nil {
		return nil, missing(err, domain.ErrMissing)
	}
	rows, err := fields(ctx, q, a)
	if err != nil {
		return nil, err
	}
	items := make([]object, 0, len(rows))
	for _, r := range rows {
		items = append(items, object{"id": r.ID, "type": r.Type, "name": r.Name, "count": r.Bindings})
	}
	return object{"doc_metadata": items, "built_in_field_enabled": enabled}, nil
}

func (s *Store) ChangeField(ctx context.Context, a domain.Scope, f domain.Field, remove bool) (domain.Field, error) {
	if !remove {
		if err := f.Validate(); err != nil {
			return f, err
		}
	}
	err := s.change(ctx, a, false, func(q *sqlc.Queries) error {
		rows, err := fields(ctx, q, a)
		if err != nil {
			return err
		}
		var before *sqlc.DatasetMetadataFieldsRow
		for _, row := range rows {
			if f.ID == row.ID {
				before = &row
			} else if !remove && f.Name == row.Name {
				return domain.Invalid("Metadata name already exists.")
			}
		}
		if f.ID == "" && !remove {
			f.ID = uuid.NewString()
			return q.AddMetadataField(ctx, sqlc.AddMetadataFieldParams{Tenant: a.Tenant, Dataset: a.Dataset, Field: f.ID, Name: f.Name, Kind: f.Type, Account: a.Account})
		}
		if before == nil {
			return domain.ErrMetadata
		}
		f.Type = before.Type
		if err = q.MoveMetadataValues(ctx, sqlc.MoveMetadataValuesParams{Tenant: a.Tenant, Dataset: a.Dataset, Field: f.ID, OldName: before.Name, NewName: f.Name, Removing: remove}); err != nil {
			return err
		}
		if remove {
			return q.DropMetadataField(ctx, sqlc.DropMetadataFieldParams{Tenant: a.Tenant, Dataset: a.Dataset, Field: f.ID})
		}
		return q.RenameMetadataField(ctx, sqlc.RenameMetadataFieldParams{Tenant: a.Tenant, Dataset: a.Dataset, Field: f.ID, Name: f.Name, Account: a.Account})
	})
	return f, err
}

func (s *Store) Builtin(ctx context.Context, a domain.Scope, enabled bool) error {
	return s.change(ctx, a, false, func(q *sqlc.Queries) error {
		if err := q.ToggleBuiltinMetadata(ctx, sqlc.ToggleBuiltinMetadataParams{Tenant: a.Tenant, Dataset: a.Dataset, Enabled: enabled}); err != nil {
			return err
		}
		return q.RefreshBuiltinMetadata(ctx, sqlc.RefreshBuiltinMetadataParams{Tenant: a.Tenant, Dataset: a.Dataset, Enabled: enabled, Documents: []string{}})
	})
}

func refreshMetadata(ctx context.Context, q *sqlc.Queries, a domain.Scope, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	enabled, err := q.MetadataEnabled(ctx, sqlc.MetadataEnabledParams{Tenant: a.Tenant, Dataset: a.Dataset})
	if err != nil || !enabled {
		return err
	}
	return q.RefreshBuiltinMetadata(ctx, sqlc.RefreshBuiltinMetadataParams{Tenant: a.Tenant, Dataset: a.Dataset, Enabled: true, Documents: ids})
}

func (s *Store) DocumentMetadata(ctx context.Context, a domain.Scope, ops []domain.MetadataOperation) error {
	return s.change(ctx, a, false, func(q *sqlc.Queries) error {
		rows, err := fields(ctx, q, a)
		if err != nil {
			return err
		}
		byID := map[string]domain.Field{}
		for _, r := range rows {
			byID[r.ID] = domain.Field{ID: r.ID, Type: r.Type, Name: r.Name}
		}
		ids := make([]string, 0, len(ops))
		for _, op := range ops {
			if uuid.Validate(op.Document) != nil {
				return domain.ErrDocument
			}
			if op.Values == nil {
				return domain.Invalid("metadata_list is required.")
			}
			values := object{}
			bindings := make([]string, 0, len(op.Values))
			for _, v := range op.Values {
				f, ok := byID[v.ID]
				if !ok {
					return domain.ErrMetadata
				}
				if err = f.Accept(v.Value); err != nil {
					return err
				}
				values[f.Name] = v.Value
				bindings = append(bindings, f.ID)
			}
			b, err := json.Marshal(values)
			if err != nil {
				return err
			}
			n, err := q.WriteDocumentMetadata(ctx, sqlc.WriteDocumentMetadataParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: op.Document, Fields: b, MergeFields: op.Partial})
			if err != nil {
				return err
			}
			if n == 0 {
				return domain.ErrDocument
			}
			if !op.Partial {
				if err = q.ClearMetadataBindings(ctx, sqlc.ClearMetadataBindingsParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: op.Document}); err != nil {
					return err
				}
			}
			if err = q.AddMetadataBindings(ctx, sqlc.AddMetadataBindingsParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: op.Document, Fields: bindings, Account: a.Account}); err != nil {
				return err
			}
			ids = append(ids, op.Document)
		}
		return refreshMetadata(ctx, q, a, ids)
	})
}
