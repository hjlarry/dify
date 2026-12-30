package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestAsyncSourceImport(t *testing.T) {
	for _, tc := range []struct {
		kind, op string
		fields   domain.Object
	}{
		{"website-crawl-import", "importSelectedSourceCrawl", domain.Object{"sourceUrls": []any{"https://example.test"}}},
		{"online-document-import", "importSourceWorkflow", domain.Object{"items": []any{domain.Object{"workspace_id": "ws", "page_id": "p", "type": "page", "provider_item_id": "w.p"}}}},
		{"online-drive-import", "importSourceWorkflow", domain.Object{"items": []any{domain.Object{"id": "item", "name": "file", "providerItemId": "x"}}}},
		{"crawl-preview-selection", "selectCrawlPreviewPages", domain.Object{"preview_workflow_id": "prev", "pageIds": []any{"page"}}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			s, target, space := productService(t)
			store := &finishStore{}
			s.Store = store
			src := initialEntry(space)
			tc.fields["kind"] = tc.kind
			tc.fields["sync_policy"] = domain.Object{"mode": "manual", "enabled": false}
			started, writes := 0, 0
			s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
				switch g.Operation {
				case "getSourceWorkflow":
					f := initialRun(space, "completed")
					f["id"] = "prev"
					return f, nil
				case tc.op:
					started++
					p := c.Payload.(domain.Object)
					if c.Idempotency != "request-one" || p["syncPolicy"] != nil || p["sourceUpdate"] != nil {
						t.Fatal(c)
					}
					switch tc.kind {
					case "crawl-preview-selection":
						if g.Resource != "prev" || p["pageIds"] == nil {
							t.Fatal(p)
						}
					case "website-crawl-import":
						if p["replaceExistingSelection"] != true || p["sourceUrls"] == nil {
							t.Fatal(p)
						}
					default:
						if p["kind"] != tc.kind || p["items"] == nil {
							t.Fatal(p)
						}
					}
					return initialRun(space, "queued"), nil
				case "getSource":
					return src, nil
				case "updateSource":
					writes++
					p := c.Payload.(domain.Object)
					src["status"], src["metadata"] = p["status"], p["metadata"]
					return src, nil
				}
				t.Fatal(g.Operation)
				return nil, nil
			}
			for range 2 {
				if _, err := s.ImportSource(t.Context(), target, "s", "request-one", tc.fields); err != nil {
					t.Fatal(err)
				}
			}
			if started != 2 || writes != 1 || len(store.queued) != 2 || store.queued[0].ID() != store.queued[1].ID() {
				t.Fatal(started, writes, store)
			}
			if tc.kind == "crawl-preview-selection" {
				if _, err := s.ImportSource(t.Context(), target, "new", "request-one", tc.fields); !errors.Is(err, domain.ErrPreviewSource) {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestSourceRetryConflict(t *testing.T) {
	for _, state := range []string{"completed", "raced", "accepted", "rejected"} {
		s, target, space := productService(t)
		store := &finishStore{}
		s.Store = store
		reads, retries := 0, 0
		s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, _ domain.ProductCall) (any, error) {
			switch g.Operation {
			case "getSourceWorkflow":
				reads++
				if state == "completed" || reads == 2 && state == "raced" {
					return initialRun(space, "completed"), nil
				}
				return initialRun(space, "failed"), nil
			case "retrySourceWorkflow":
				retries++
				if state == "accepted" {
					return initialRun(space, "queued"), nil
				}
				return nil, domain.SpaceRejection(409)
			case "getSource":
				src := initialEntry(space)
				src["metadata"] = domain.Object{"providerKind": "website", "initialImport": domain.Object{"workflowId": "wf"}}
				return src, nil
			case "updateSource":
				src := initialEntry(space)
				src["status"] = "syncing"
				return src, nil
			}
			t.Fatal(g.Operation)
			return nil, nil
		}
		_, err := s.RetrySourceImport(t.Context(), target, "wf")
		if state == "rejected" {
			if !errors.Is(err, domain.SpaceRejection(409)) || len(store.queued) != 0 {
				t.Fatal(state, err)
			}
		} else if err != nil || len(store.queued) != 1 {
			t.Fatal(state, err)
		}
		if (state == "completed") != (retries == 0) || retries > 1 {
			t.Fatal(state, retries)
		}
	}
}
