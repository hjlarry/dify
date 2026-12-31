package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestSpaceSettingsWriteBoundaries(t *testing.T) {
	s, p, remote := productService(t)
	model := domain.Object{"model": "model", "pluginId": "vendor/models", "provider": "demo"}
	body := domain.Object{"embedding": model, "expectedRevision": 11}
	unavailable := domain.ErrProductOperation
	if _, err := s.UpdateSpaceSettings(t.Context(), p, body); !errors.Is(err, unavailable) {
		t.Fatal(err)
	}
	current := domain.Object{"configurationState": "active", "activeProfileAvailable": true, "revision": 11,
		"capabilities": domain.Object{"deep": false, "query": true, "index": true, "ingest": true, "sourceSync": true, "research": false},
		"embedding":    nil, "retrieval": nil, "issues": []any{}}
	grant := s.Spaces.issue
	for _, tc := range []struct {
		name       string
		draft      bool
		deny, fail int
		reply      any
		wantCalls  int
	}{
		{"before read", false, 1, 0, nil, 0},
		{"read interrupted", false, 0, 1, nil, 1},
		{"before write", false, 2, 0, nil, 1},
		{"write failed", false, 0, 2, nil, 2},
		{"draft failed", true, 0, 2, nil, 2},
		{"wrong response", false, 0, 0, []any{}, 2},
		{"malformed profile", false, 0, 0, domain.Object{}, 2},
		{"foreign migration", false, 0, 0, domain.Object{"id": "job", "knowledgeSpaceId": "different", "changedKind": "embedding", "checkpoint": "queued", "runState": "queued", "rebuildScope": "clone-publication", "createdAt": initialAt, "updatedAt": initialAt}, 2},
		{"refresh failed", false, 0, 3, model, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receipts, calls := 0, 0
			current["activeProfileRevisions"] = domain.Object{"embedding": 2, "retrieval": 3}
			if tc.draft {
				current["activeProfileRevisions"] = domain.Object{}
			}
			s.Spaces.issue = func(ctx context.Context, a domain.SpaceAccess) (domain.SpaceGrant, error) {
				receipts++
				if receipts == tc.deny {
					return domain.SpaceGrant{}, domain.ErrSpaceDenied
				}
				return grant(ctx, a)
			}
			s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
				calls++
				if g.Space != remote {
					t.Fatal(g.Space)
				}
				if calls == tc.fail {
					return nil, domain.SpaceRejection(503)
				}
				if g.Operation == "getSettings" {
					return current, nil
				}
				return tc.reply, nil
			}
			result, err := s.UpdateSpaceSettings(t.Context(), p, body)
			if err == nil || result != nil || calls != tc.wantCalls {
				t.Fatal(result, err, receipts, calls)
			}
			if tc.deny > 0 && !errors.Is(err, domain.ErrProductAccess) || tc.fail > 0 && !errors.Is(err, domain.SpaceRejection(503)) {
				t.Fatal(err)
			}
		})
	}
}
