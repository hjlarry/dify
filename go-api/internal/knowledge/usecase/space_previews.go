package usecase

import (
	"context"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// Static image metadata may come from KnowledgeFS. A display name or a
// signed link is only issued for an upload the current account still owns.
func (s *Service) showQueryImages(ctx context.Context, g domain.SpaceGrant, result domain.Object) error {
	images := map[string][]domain.Object{}
	collect := func(row domain.Object) {
		entries, _ := row["query_images"].([]any)
		for _, v := range entries {
			image, ok := v.(domain.Object)
			if !ok {
				continue
			}
			image["name"], image["preview_url"] = nil, nil
			id := productText(image, "upload_file_id")
			if len(id) == 36 && uuid.Validate(id) == nil {
				images[id] = append(images[id], image)
			}
		}
	}
	collect(result)
	rows, _ := result["data"].([]any)
	for _, v := range rows {
		row, _ := v.(domain.Object)
		collect(row)
	}
	if len(images) == 0 || g.Channel != "interactive" || g.Role != "account" {
		return nil
	}
	ids := make([]string, 0, len(images))
	for id := range images {
		ids = append(ids, id)
	}
	files, err := s.Store.QueryImagePreviews(ctx, g.Tenant, g.User, ids)
	if err != nil {
		return err
	}
	for _, f := range files {
		url, err := s.Files.URL(f.ID, "file", false)
		if err != nil {
			return err
		}
		for _, image := range images[f.ID] {
			image["name"], image["preview_url"] = f.Name, url
			if image["byte_size"] == nil {
				image["byte_size"] = f.Size
			}
			if productText(image, "mime_type") == "" && f.Media != "" {
				image["mime_type"] = f.Media
			}
		}
	}
	return nil
}
