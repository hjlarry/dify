package usecase

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) EditSource(ctx context.Context, t ProductTarget, source string, raw domain.Object) (domain.Object, error) {
	edit, err := productPayload("SourceUpdatePayload", raw)
	if err != nil {
		return nil, err
	}
	i := sourceSession{s, t}
	if edit["syncPolicy"] != nil {
		current, err := i.readSource(ctx, source)
		if err != nil {
			return nil, err
		}
		if edit["expectedVersion"] == nil {
			edit["expectedVersion"] = current["version"]
		}
		if selection, ok := edit["selection"].(domain.Object); ok {
			changed, err := changesSource(current, edit, selection)
			if err != nil {
				return nil, err
			}
			if changed {
				return i.reimport(ctx, source, edit, selection)
			}
			delete(edit, "selection")
		}
		rev, err := i.policyRevision(ctx, source)
		if err != nil {
			return nil, err
		}
		edit["expectedPolicyRevision"] = rev
	}
	result, err := s.spaceJSON(ctx, t, "updateSource", source, domain.ProductCall{Payload: edit}, "SourceResponse")
	if err == nil && result["id"] != source {
		return nil, domain.ErrRetrieval
	}
	return result, err
}

func (i sourceSession) reimport(ctx context.Context, source string, edit, selection domain.Object) (domain.Object, error) {
	update := domain.Object{"expectedVersion": edit["expectedVersion"], "status": "disabled"}
	for _, key := range []string{"name", "metadata", "providerParameters", "uri"} {
		if x := edit[key]; x != nil {
			update[key] = x
		}
	}
	kind := productText(selection, "kind")
	input := domain.Object{"syncPolicy": edit["syncPolicy"]}
	if kind == "website_crawl" {
		input["kind"], input["sourceUrls"] = "website-crawl-import", selection["sourceUrls"]
	} else {
		input["kind"], input["items"] = strings.ReplaceAll(kind, "_", "-")+"-import", selection["items"]
		meta := domain.Object{}
		if changes, ok := update["metadata"].(domain.Object); ok {
			maps.Copy(meta, changes)
		}
		meta[providerSelection] = nil
		update["metadata"] = meta
	}
	key := fmt.Sprintf("source-edit:%s:%v", source, edit["expectedVersion"])
	run, err := i.startImport(ctx, source, key, input, update)
	if err != nil {
		return nil, err
	}
	row, err := i.readSource(ctx, source)
	if err != nil {
		return nil, err
	}
	row["sync_workflow"] = run
	return row, nil
}
