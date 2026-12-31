package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestSourceSelection(t *testing.T) {
	urls := []any{"https://a.test/path", "https://b.test/"}
	selection := domain.Object{"kind": "website_crawl", "sourceUrls": urls}
	meta := domain.Object{"initialPreview": domain.Object{"requestedSourceUrls": []any{"https://B.test", "https://a.test:443/path/#top"}}, "parameters": domain.Object{"n": json.Number("1")}}
	src := domain.Object{"type": "web", "status": "active", "metadata": meta}
	for _, params := range []any{true, 1, json.Number("1.0"), 1.0} {
		changed, err := changesSource(src, domain.Object{"metadata": domain.Object{"syncPolicy": 1}, "providerParameters": domain.Object{"n": params}}, selection)
		if err != nil || changed {
			t.Fatal(params, changed, err)
		}
	}
	meta["__knowledgeFsWebsiteSelection"] = domain.Object{"version": 1, "sourceUrls": []any{urls[0], urls[1], urls[1]}}
	if changed, _ := changesSource(src, nil, selection); !changed {
		t.Fatal("multiplicity lost")
	}
	if sourceEqual(json.Number("9007199254740993"), json.Number("9007199254740993.0")) || !sourceEqual(json.Number("9007199254740992"), json.Number("9007199254740992.0")) {
		t.Fatal("rounded integer")
	}
	meta["providerKind"] = "online-drive"
	if _, err := changesSource(src, nil, selection); !errors.Is(err, domain.ErrSourceKind) {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte("online-drive\x00中文"))
	meta[providerSelection] = domain.Object{"identityHashes": []any{hex.EncodeToString(hash[:])}}
	item := domain.Object{"providerItemId": "中文"}
	selection = domain.Object{"kind": "online_drive", "items": []any{item, item}}
	if changed, err := changesSource(src, nil, selection); err != nil || changed {
		t.Fatal(changed, err)
	}
	src["status"] = "error"
	if changed, _ := changesSource(src, nil, selection); !changed {
		t.Fatal("failed import not restarted")
	}
}

func TestSourceReselection(t *testing.T) {
	s, target, space := productService(t)
	store := &finishStore{}
	s.Store = store
	src := initialEntry(space)
	meta := src["metadata"].(domain.Object)
	meta["crawled"] = domain.Object{"https://wiki.test": true}
	gets, writes, starts := 0, 0, 0
	s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
		switch g.Operation {
		case "getSource":
			gets++
			return src, nil
		case "getSourceSyncPolicy":
			return nil, domain.SpaceRejection(404)
		case "updateSource":
			writes++
			body := c.Payload.(domain.Object)
			if body["selection"] != nil || body["expectedVersion"] != 1 || body["expectedPolicyRevision"] != int64(0) || body["syncPolicy"] == nil {
				t.Fatal(body)
			}
			return src, nil
		case "importSelectedSourceCrawl":
			starts++
			body := c.Payload.(domain.Object)
			update := body["sourceUpdate"].(domain.Object)
			if update["status"] != "disabled" || body["desiredSyncPolicy"] == nil || update["name"] != "New" || update["expectedVersion"] != 1 || c.Idempotency != "source-edit:s:1" {
				t.Fatal(c)
			}
			return initialRun(space, "queued"), nil
		}
		t.Fatal(g.Operation)
		return nil, nil
	}
	selection := domain.Object{"kind": "website_crawl", "sourceUrls": []any{"https://wiki.test/"}}
	raw := domain.Object{"name": "New", "selection": selection}
	if _, err := s.EditSource(t.Context(), target, "s", raw); !errors.Is(err, domain.ErrProductRequest) || gets != 0 {
		t.Fatal(err)
	}
	raw["sync_policy"] = domain.Object{"enabled": false, "mode": "manual"}
	if _, err := s.EditSource(t.Context(), target, "s", raw); err != nil || writes != 1 || starts != 0 {
		t.Fatal(err, writes, starts)
	}
	selection["sourceUrls"] = []any{"https://other.test"}
	out, err := s.EditSource(t.Context(), target, "s", raw)
	if err != nil || writes != 1 || starts != 1 || gets != 3 || out["sync_workflow"] == nil || len(store.queued) != 1 {
		t.Fatal(err, gets, writes, starts, out)
	}
}

func TestSourceDriveReselection(t *testing.T) {
	for _, fail := range []string{"read", "type", "import", "foreign", "refresh", "ok"} {
		t.Run(fail, func(t *testing.T) {
			s, target, space := productService(t)
			store := &finishStore{}
			s.Store = store
			entry := initialEntry(space)
			entry["metadata"] = domain.Object{"providerKind": "online-drive"}
			if fail == "type" {
				entry["metadata"] = domain.Object{"providerKind": "online-document"}
			}
			gets, starts := 0, 0
			s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
				switch g.Operation {
				case "getSource":
					gets++
					if fail == "read" || fail == "refresh" && gets == 2 {
						return nil, domain.ErrRetrieval
					}
					return entry, nil
				case "importSourceWorkflow":
					starts++
					b := c.Payload.(domain.Object)
					update := b["sourceUpdate"].(domain.Object)
					meta := update["metadata"].(domain.Object)
					if v, exists := meta[providerSelection]; !exists || v != nil || meta["folder"] != "new" || b["kind"] != "online-drive-import" || update["status"] != "disabled" || c.Idempotency != "source-edit:s:1" || b["desiredSyncPolicy"] == nil {
						t.Fatal(c)
					}
					if fail == "import" {
						return nil, domain.ErrRetrieval
					}
					run := initialRun(space, "running")
					if fail == "foreign" {
						run["sourceId"] = "other"
					}
					return run, nil
				default:
					t.Fatal(g.Operation)
				}
				return nil, nil
			}
			item := domain.Object{"id": "abc", "providerItemId": "a", "name": "file"}
			raw := domain.Object{"selection": domain.Object{"kind": "online_drive", "items": []any{item}}, "metadata": domain.Object{"folder": "new"}, "sync_policy": domain.Object{"enabled": false, "mode": "manual"}}
			row, err := s.EditSource(t.Context(), target, "s", raw)
			want := map[string]error{"read": domain.ErrRetrieval, "type": domain.ErrSourceKind, "foreign": domain.ErrProductUpstream, "import": domain.ErrRetrieval, "refresh": domain.ErrRetrieval}[fail]
			if !errors.Is(err, want) || (err != nil && row != nil) {
				t.Fatal(err, row)
			}
			if (starts == 0) != (fail == "read" || fail == "type") || starts > 1 {
				t.Fatal(starts)
			}
			if fail == "ok" || fail == "refresh" {
				if len(store.queued) != 1 || store.queued[0].Workflow != "wf" || store.queued[0].Source != "s" || gets != 2 {
					t.Fatal(gets, store.queued)
				}
				if fail == "ok" && row["sync_workflow"].(domain.Object)["id"] != "wf" {
					t.Fatal(row)
				}
			} else if len(store.queued) != 0 {
				t.Fatal(store.queued)
			}
		})
	}
}
