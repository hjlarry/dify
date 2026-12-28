package workflow

import (
	"context"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

// The attachment store is private to the model. Never grant these files
// to the owner-wide resolver used for Start inputs, HTTP or tool requests.
func (s *Service) segmentImages(ctx context.Context, store *adapter.Files, o domain.RunOwner, segment string, direct []string) ([]engine.File, error) {
	ids, err := s.Runs.RetrievedImages(ctx, o, segment, direct)
	if err != nil {
		return nil, err
	}
	var result []engine.File
	for _, id := range ids {
		item, err := store.Resolve(ctx, engine.Fields{"transfer_method": "local_file", "upload_file_id": id}, true)
		if err != nil {
			return nil, err
		}
		if item.Type == "image" {
			result = append(result, item)
		}
	}
	return result, nil
}

// Direct apps pass only typed, in-process results from Knowledge.Retrieve.
// Neither context text nor the caller's array of file references grants access.
func (s *Service) PromptMedia(ctx context.Context, o domain.RunOwner, selected *knowledge.Result) (nodes.PromptMedia, []engine.File, error) {
	store := s.files(domain.Job{Execution: domain.Execution{Owner: o}})
	media := nodes.PromptMedia{Loader: store}
	var images []engine.File
	if selected == nil {
		return media, nil, nil
	}
	for _, source := range selected.Sources {
		attachments, _ := source["files"].([]knowledge.Object)
		if len(attachments) == 0 {
			continue
		}
		m := knowledge.Child(source["metadata"])
		segment := knowledge.Text(m["segment_id"])
		if segment == "" || m["_source"] != "knowledge" || m["data_source_type"] == "external" {
			continue
		}
		ids := make([]string, 0, len(attachments))
		for _, f := range attachments {
			ids = append(ids, knowledge.Text(f["id"]))
		}
		items, err := s.segmentImages(ctx, store, o, segment, ids)
		if err != nil {
			return media, nil, err
		}
		images = append(images, items...)
	}
	return media, images, nil
}
