package workflow

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

var materialMedia = regexp.MustCompile("^[a-z0-9!#$%&'+.^_`|~-]+/[a-z0-9!#$%&'+.^_`|~-]+$")

func checkMaterial(f engine.File, files bool, l knowledge.UploadLimits) error {
	if f.Size < 0 || !materialMedia.MatchString(mediaMIME(f.MIMEType)) {
		return domain.ErrMaterialMetadata
	}
	if !files {
		return domain.ErrMaterialMedia
	}
	ext := strings.ToLower(f.Extension)
	if slices.Contains(l.Blocked, ext) {
		return domain.ErrMaterialType
	}
	parsed, err := l.Prepare(knowledge.FileInput{Name: f.Filename, Media: f.MIMEType}, false)
	if errors.Is(err, knowledge.ErrBlocked) {
		return domain.ErrMaterialType
	}
	if err != nil {
		return domain.ErrMaterialMetadata
	}
	limit := min(l.SizeLimit(f.Type), l.SizeLimit(knowledge.FileKind(ext)), l.SizeLimit(knowledge.FileKind(parsed.Extension)))
	if f.Size > int64(limit)<<20 {
		return domain.ErrMaterialSize
	}
	return nil
}

func (s *Service) callMaterials(ctx context.Context, p domain.CallParent, refs []string, files bool) ([]engine.File, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	if s.Knowledge == nil {
		return nil, domain.ErrMaterialCheck
	}
	items, err := s.Runs.CallMaterials(ctx, p, refs, false)
	if err != nil {
		return nil, err
	}
	filesOut := make([]engine.File, 0, len(items))
	for _, item := range items {
		if err := checkMaterial(item.File, files, s.Knowledge.Files.Limits); err != nil {
			return nil, err
		}
		filesOut = append(filesOut, item.File)
	}
	return filesOut, nil
}
