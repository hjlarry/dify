package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type initialAccess = Access
type initialSourceStore struct {
	initialAccess
	actor, tenant string
	credentials   int
}

func (s *initialSourceStore) SourceCredential(_ context.Context, scope domain.Scope, p domain.SourceProvider, id string, stored bool) (domain.SourceCredential, error) {
	s.credentials++
	if stored || scope.Tenant != s.tenant || scope.Account != s.actor || p.Plugin != "langgenius/firecrawl_datasource" || p.Name != "Fire-Crawl" || id != "" {
		return domain.SourceCredential{}, domain.ErrSourceCredential
	}
	return domain.SourceCredential{ID: "live", Name: "team", Sealed: "never-forward"}, nil
}

const initialAt = "2026-06-10T17:18:19.325Z"

func initialEntry(remote string) domain.Object {
	return domain.Object{"knowledgeSpaceId": remote, "id": "s", "name": "Wiki", "type": "web", "status": "disabled", "version": 1, "createdAt": initialAt, "updatedAt": initialAt, "uri": "https://example.test/", "permissionScope": []any{}, "metadata": domain.Object{"preview": true}}
}
func initialConnection(remote string, configuration domain.Object) domain.Object {
	return domain.Object{"id": "conn", "knowledgeSpaceId": remote, "name": "team", "authKind": "endpoint", "providerId": "plugin-daemon-website", "configuration": configuration, "status": "active", "scopes": []any{}, "version": 1, "createdAt": initialAt, "updatedAt": initialAt}
}

func TestInitialSourceBinding(t *testing.T) {
	ctx := t.Context()
	s, target, space := productService(t)
	store := &initialSourceStore{tenant: target.Tenant, actor: target.User}
	s.Store = store
	p, err := prepareInitial(initialJob(t, initialWebsite))
	if err != nil {
		t.Fatal(err)
	}
	run := initialImport{sourceSession{s, target}, p}
	var calls []string
	var existing domain.Object
	var status string
	s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
		calls = append(calls, g.Operation)
		data, _ := json.Marshal(c.Payload)
		if strings.Contains(string(data), "never-forward") {
			t.Fatal("credential escaped")
		}
		page := func(items ...any) domain.Object { return domain.Object{"items": items} }
		switch g.Operation {
		case "listSources":
			if c.Query["limit"] != "200" {
				t.Fatal(c.Query)
			}
			if existing != nil {
				return page(existing), nil
			}
			return domain.Object{"items": []any{}}, nil
		case "listSourceProviders":
			return page(domain.Object{"id": "plugin-daemon-website", "available": true, "authKinds": []any{"endpoint"}, "configuration": []any{}, "capabilities": []any{"website-crawl"}, "displayName": "Website"}), nil
		case "listSourceConnections":
			if c.Query["cursor"] == "" || status == "loop" {
				r := page(initialConnection(space, p.configuration("stale")))
				r["nextCursor"] = "next"
				return r, nil
			}
			if c.Query["cursor"] != "next" {
				t.Fatal(c.Query)
			}
			if status == "" {
				return domain.Object{"items": []any{}}, nil
			}
			r := initialConnection(space, p.configuration("live"))
			r["status"] = status
			return page(r), nil
		case "createSourceConnection":
			raw := c.Payload.(domain.Object)
			if len(raw["credentials"].(domain.Object)) != 0 || raw["configuration"].(domain.Object)["credentialId"] != "live" || raw["name"] != "team" {
				t.Fatal("bad binding")
			}
			return initialConnection(space, p.configuration("live")), nil
		case "createSource":
			raw := c.Payload.(domain.Object)
			if raw["connectionId"] != "conn" || raw["status"] != "disabled" {
				t.Fatal(raw)
			}
			existing = initialEntry(space)
			existing["metadata"] = raw["metadata"]
			return existing, nil
		}
		t.Fatal(g.Operation)
		return nil, nil
	}
	if id, err := run.ensureSource(ctx); err != nil || productText(id, "id") != "s" || !slices.Equal(calls, []string{"listSources", "listSourceProviders", "listSourceConnections", "listSourceConnections", "createSourceConnection", "createSource"}) {
		t.Fatal(id, calls, err)
	}
	calls = nil
	if id, err := run.ensureSource(ctx); err != nil || productText(id, "id") != "s" || store.credentials != 1 || !slices.Equal(calls, []string{"listSources"}) {
		t.Fatal(id, calls, err)
	}
	for state, want := range map[string]error{"loop": domain.ErrRetrieval, "provisioning": errInitialPending, "active": nil, "revoked": domain.ErrSourceCredential} {
		calls, status, existing = nil, state, nil
		if _, err := run.ensureSource(ctx); !errors.Is(err, want) || slices.Contains(calls, "createSourceConnection") {
			t.Fatal(state, err, calls)
		}
	}
}
