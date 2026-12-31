package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type SourceMigrationStore interface {
	SourceTargets(context.Context, domain.SourceMigrationTarget) ([]domain.SourceMigrationTarget, error)
	SourceSnapshot(context.Context, string, domain.SourceProvider) (domain.SourceSnapshot, error)
	MigrateSources(context.Context, string, domain.SourceProvider, domain.SourceSnapshot, []domain.SourceCredential) error
}

type SourceMigration struct {
	Store   SourceMigrationStore
	Vault   provider.Vault
	Install func(ctx context.Context, tenant, plugin string) error
}

type SourceMigrationReport struct {
	Notion, Firecrawl, Jina, Skipped, Failed int
}

func (m SourceMigration) Run(ctx context.Context, dry bool) (out SourceMigrationReport, err error) {
	var first domain.SourceMigrationTarget
	after := domain.SourceMigrationTarget{Tenant: uuid.Nil.String()}
	for {
		targets, err := m.Store.SourceTargets(ctx, after)
		if err != nil {
			return out, err
		}
		if len(targets) == 0 {
			break
		}
		for _, target := range targets {
			after = target
			n, skipped, err := m.transform(ctx, target, dry)
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			if err != nil {
				if out.Failed == 0 {
					first = target
				}
				out.Failed++
				continue
			}
			out.Skipped += skipped
			switch target.Provider {
			case "notion_datasource":
				out.Notion += n
			case "firecrawl":
				out.Firecrawl += n
			case "jinareader":
				out.Jina += n
			}
		}
	}
	if out.Failed > 0 {
		return out, fmt.Errorf("%d datasource groups failed, first workspace %s provider %s", out.Failed, first.Tenant, first.Provider)
	}
	return out, nil
}

func (m SourceMigration) transform(ctx context.Context, t domain.SourceMigrationTarget, dry bool) (int, int, error) {
	p, err := domain.LookupSource(t.Provider)
	if err != nil {
		return 0, 0, err
	}
	snapshot, err := m.Store.SourceSnapshot(ctx, t.Tenant, p)
	if err != nil {
		return 0, 0, err
	}
	byName := map[string]domain.SourceCredential{}
	seen := map[string]bool{}
	for _, c := range snapshot.Existing {
		byName[c.Name] = c
		seen[c.ID] = true
	}
	var pending []domain.SourceCredential
	for i, b := range snapshot.Bindings {
		// Stable across retries, including user renames and secret rotations.
		id := uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify/datasource/"+t.Tenant+"/"+t.Provider+"/"+b.ID)).String()
		if seen[id] || b.Settings == "" {
			continue
		}
		name := "Auth " + strconv.Itoa(i+1)
		row, expected, err := m.credential(ctx, t.Tenant, p, b)
		if err != nil {
			return 0, 0, err
		}
		if old, ok := byName[name]; ok {
			// A prior Python run generated a random ID. Reuse an exact match
			// only, and never overwrite an operator's existing credential.
			if old.Owner != "" || old.AuthType != row.AuthType || !m.matches(ctx, t.Tenant, p, expected, old) {
				return 0, 0, domain.ErrSourceCredential
			}
			continue
		}
		row.ID, row.Name = id, name
		pending = append(pending, row)
	}
	if !dry && len(snapshot.Bindings) > 0 {
		if m.Install != nil {
			if err = m.Install(ctx, t.Tenant, p.Plugin); err != nil {
				return 0, 0, err
			}
		}
		if len(pending) > 0 {
			if err = m.Store.MigrateSources(ctx, t.Tenant, p, snapshot, pending); err != nil {
				return 0, 0, err
			}
		}
	}
	return len(pending), len(snapshot.Bindings) - len(pending), nil
}

func (m SourceMigration) matches(ctx context.Context, tenant string, p domain.SourceProvider, expected provider.Credentials, old domain.SourceCredential) bool {
	values, err := m.Vault.Decrypt(ctx, tenant, old.Sealed, []string{p.Secret})
	return err == nil && reflect.DeepEqual(values, expected)
}

func (m SourceMigration) credential(ctx context.Context, tenant string, p domain.SourceProvider, b domain.LegacyBinding) (domain.SourceCredential, provider.Credentials, error) {
	avatar := "default"
	row := domain.SourceCredential{AuthType: "api-key", Avatar: &avatar}
	var fields map[string]any
	if json.Unmarshal([]byte(b.Settings), &fields) != nil || fields == nil {
		return row, nil, domain.ErrSourceCredential
	}
	if p.Name == "notion_datasource" {
		if b.AccessToken == "" {
			return row, nil, domain.ErrSourceCredential
		}
		if icon, _ := fields["workspace_icon"].(string); icon != "" {
			avatar = icon
		}
		row.AuthType = "oauth2"
		values := provider.Credentials{p.Secret: b.AccessToken, "workspace_id": fields["workspace_id"], "workspace_name": fields["workspace_name"], "workspace_icon": fields["workspace_icon"]}
		raw, err := m.Vault.Encrypt(ctx, tenant, values, []string{p.Secret})
		row.Sealed = raw
		return row, values, err
	}
	// These API keys are already tenant ciphertext. Validate using the
	// workspace key, then copy the original bytes without double wrapping.
	config, ok := fields["config"].(map[string]any)
	if !ok {
		return row, nil, domain.ErrSourceCredential
	}
	key, ok := config["api_key"].(string)
	if !ok || key == "" {
		return row, nil, domain.ErrSourceCredential
	}
	data, err := json.Marshal(provider.Credentials{p.Secret: key})
	if err != nil {
		return row, nil, err
	}
	values, err := m.Vault.Decrypt(ctx, tenant, string(data), []string{p.Secret})
	if err != nil || domain.Text(values[p.Secret]) == "" {
		return row, nil, domain.ErrSourceCredential
	}
	stored := provider.Credentials{"integration_secret": key}
	if p.Name == "firecrawl" {
		values["base_url"] = config["base_url"]
		stored = provider.Credentials{p.Secret: key, "base_url": config["base_url"]}
	}
	data, err = json.Marshal(stored)
	row.Sealed = string(data)
	return row, values, err
}
