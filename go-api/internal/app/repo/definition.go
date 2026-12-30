package repo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) SharedDefinition(ctx context.Context, app identity.WebApp) (domain.WebDefinition, error) {
	var d domain.WebDefinition
	r, err := sqlc.New(s.Pool).SharedDefinition(ctx, sqlc.SharedDefinitionParams{Tenant: app.Tenant, App: app.App, Site: app.Site, Code: app.Code, Workflow: app.Workflow, ModelConfig: app.ModelConfig})
	if err != nil {
		return d, missing(err, identity.ErrWebMissing)
	}
	switch r.Mode {
	case "workflow", "advanced-chat":
		if r.Graph == "" {
			return d, identity.ErrWebMissing
		}
	case "chat", "agent-chat":
		if len(r.Model) == 0 {
			return d, identity.ErrWebMissing
		}
	case "agent":
		if r.Agent == "" {
			return d, identity.ErrWebMissing
		}
	default:
		return d, identity.ErrWebMissing
	}
	return decodeDefinition(r)
}

func (s *Store) ServiceDefinition(ctx context.Context, subject identity.ServiceSubject) (domain.WebDefinition, error) {
	return s.definition(ctx, subject, false)
}

func (s *Store) PluginApp(ctx context.Context, tenant, id string) (identity.ServiceSubject, error) {
	row, err := sqlc.New(s.Pool).PluginApp(ctx, sqlc.PluginAppParams{Tenant: tenant, App: id})
	if err != nil {
		return identity.ServiceSubject{}, missing(err, identity.ErrAppMissing)
	}
	return identity.ServiceSubject{TenantID: tenant, AppID: id, Mode: row.Mode, Name: row.Name, MaxActiveRequests: row.MaxActiveRequests, OwnerID: row.OwnerID, WorkflowID: row.WorkflowID, ModelConfigID: row.ModelConfigID}, nil
}

func (s *Store) PluginDefinition(ctx context.Context, subject identity.ServiceSubject) (domain.WebDefinition, error) {
	return s.definition(ctx, subject, true)
}

func (s *Store) definition(ctx context.Context, subject identity.ServiceSubject, plugin bool) (domain.WebDefinition, error) {
	r, err := sqlc.New(s.Pool).SharedDefinition(ctx, sqlc.SharedDefinitionParams{Service: true, Plugin: plugin, Tenant: subject.TenantID, App: subject.AppID, Workflow: subject.WorkflowID, ModelConfig: subject.ModelConfigID})
	if err != nil {
		return domain.WebDefinition{}, missing(err, identity.ErrAppMissing)
	}
	if r.Mode != subject.Mode {
		return domain.WebDefinition{}, identity.ErrAppBroken
	}
	return decodeDefinition(r)
}

func decodeDefinition(r sqlc.SharedDefinitionRow) (domain.WebDefinition, error) {
	var d domain.WebDefinition
	d.Language = r.SiteLanguage
	d.Features, d.Agent, d.Model = r.Features, r.Agent, r.Model
	if r.Graph != "" {
		d.Graph = &domain.PublishedGraph{}
		if err := json.Unmarshal([]byte(r.Graph), d.Graph); err != nil {
			return d, err
		}
	}
	return d, nil
}

func (s *Store) ToolIcons(ctx context.Context, tenant string, ids []string) (map[string]any, error) {
	out := map[string]any{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := sqlc.New(s.Pool).SharedToolIcons(ctx, sqlc.SharedToolIconsParams{Tenant: tenant, Ids: ids})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		var v any
		if json.Unmarshal([]byte(r.Icon), &v) == nil {
			out[r.ID] = v
		}
	}
	return out, nil
}

// Existing passports reference immutable revisions. Concurrent first reads
// converge on the same id, including when a Python replica wins the insert.
func (s *Store) ConnectionRevision(ctx context.Context, tenant, app, snapshot string) (string, error) {
	digest := sha256.Sum256([]byte(snapshot))
	q := sqlc.New(s.Pool)
	key := sqlc.FindConnectionRevisionParams{Tenant: tenant, App: app, Fingerprint: hex.EncodeToString(digest[:])}
	current, err := q.FindConnectionRevision(ctx, key)
	if !errors.Is(err, pgx.ErrNoRows) {
		return current, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	if err = q.AddConnectionRevision(ctx, sqlc.AddConnectionRevisionParams{Tenant: tenant, App: app, ID: id.String(), Fingerprint: key.Fingerprint, Snapshot: snapshot}); err != nil {
		return "", err
	}
	return q.FindConnectionRevision(ctx, key)
}

// LoadConnectionRevision binds the immutable snapshot to its row and scope.
// An obsolete or damaged snapshot must not silently approve a live plugin.
func (s *Store) LoadConnectionRevision(ctx context.Context, tenant, app, revision string) (connection.Contract, error) {
	var c connection.Contract
	if uuid.Validate(revision) != nil {
		return c, connection.ErrRevisionChanged
	}
	r, err := sqlc.New(s.Pool).ReadConnectionRevision(ctx, sqlc.ReadConnectionRevisionParams{Tenant: tenant, App: app, Revision: revision})
	if err != nil {
		return c, missing(err, connection.ErrRevisionChanged)
	}
	return readContract(r, tenant, app)
}

func readContract(r sqlc.ReadConnectionRevisionRow, tenant, app string) (connection.Contract, error) {
	var c connection.Contract
	hash := sha256.Sum256([]byte(r.Snapshot))
	if r.Fingerprint != hex.EncodeToString(hash[:]) || json.Unmarshal([]byte(r.Snapshot), &c) != nil || c.App != app || c.Tenant != tenant {
		return connection.Contract{}, connection.ErrRevisionChanged
	}
	canonical, err := c.Canonical()
	if err != nil || canonical != r.Snapshot {
		return connection.Contract{}, connection.ErrRevisionChanged
	}
	return c, nil
}
