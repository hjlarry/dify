package usecase

import (
	"context"

	"golang.org/x/text/cases"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// The inner bridge has a workspace identity. Only return metadata and apply
// the same Unicode case folding and ID tie break as the dataset API.
func (s *Service) DefaultSourceCredential(ctx context.Context, tenant string, p domain.SourceProvider) (domain.Object, error) {
	rows, err := s.Store.WorkspaceSourceMetadata(ctx, tenant, p)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	fold := cases.Fold().String
	pick := rows[0]
	for _, row := range rows {
		if row.Default {
			pick = row
			break
		}
		name, best := fold(row.Name), fold(pick.Name)
		if name < best || name == best && row.ID < pick.ID {
			pick = row
		}
	}
	return domain.Object{"id": pick.ID, "type": pick.AuthType, "name": pick.Name, "is_default": pick.Default}, nil
}
