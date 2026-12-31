package repo

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math/big"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/redis/go-redis/v9"
)

type Store struct {
	Events              *telemetry.Enterprise
	Objects             blob.Store
	KeyVault            *crypto.AzureKeyVault
	Cloud               bool
	Pool                *pgxpool.Pool
	Cache               *redis.Client
	Prefix, StoragePath string
}

func (s *Store) credentialKeys() crypto.CredentialKeys {
	return crypto.CredentialKeys{Root: s.StoragePath, Objects: s.Objects, Vault: s.KeyVault, Cache: s.Cache, Prefix: s.Prefix}
}

func code(size int) (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	limit := big.NewInt(int64(len(alphabet)))
	b := make([]byte, size)
	for i := range b {
		n, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		b[i] = alphabet[n.Int64()]
	}
	return string(b), nil
}

func missing(err, kind error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return kind
	}
	return err
}

func (s *Store) withApp(ctx context.Context, scope domain.Scope, fn func(q *sqlc.Queries, app sqlc.LockAppRow) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		app, err := q.LockApp(ctx, sqlc.LockAppParams{Tenant: scope.Tenant, App: scope.App})
		if err != nil {
			return missing(err, domain.ErrMissing)
		}
		return fn(q, app)
	})
}

func checkIcon(ctx context.Context, q *sqlc.Queries, tenant string, kind, icon *string) error {
	if kind == nil || *kind != "image" || icon == nil || *icon == "" {
		return nil
	}
	if uuid.Validate(*icon) != nil {
		return domain.ErrIcon
	}
	_, err := q.AppIconOwned(ctx, sqlc.AppIconOwnedParams{Tenant: tenant, Icon: *icon})
	return missing(err, domain.ErrIcon)
}

func (s *Store) Create(ctx context.Context, scope domain.Scope, m domain.Metadata, initial *domain.Draft) (string, error) {
	if err := m.Validate(true); err != nil {
		return "", err
	}
	if initial != nil && !workflowApp(m.Mode) {
		return "", domain.ErrInvalid
	}
	var id string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		var err error
		id, err = create(ctx, q, scope, m, nil)
		if err != nil || initial == nil {
			return err
		}
		// Keep the app, its site, and its first editable workflow in one commit.
		scope.App = id
		_, err = s.save(ctx, q, scope, m.Mode, sqlc.Workflow{}, *initial)
		return err
	})
	if err != nil {
		return "", err
	}
	s.created(ctx, scope.Tenant, id, m.Mode)
	return id, nil
}

func (s *Store) created(ctx context.Context, tenant, id, mode string) {
	s.Events.App(ctx, telemetry.AppCreated, tenant, id, mode)
}

func (s *Store) updated(ctx context.Context, sc domain.Scope) {
	s.Events.App(ctx, telemetry.AppUpdated, sc.Tenant, sc.App, "")
}

func createAppRecord(ctx context.Context, q *sqlc.Queries, scope domain.Scope, m domain.Metadata) (string, error) {
	if m.IconType == nil {
		emoji := "emoji"
		m.IconType = &emoji
	}
	if err := checkIcon(ctx, q, scope.Tenant, m.IconType, m.Icon); err != nil {
		return "", err
	}
	return q.CreateApp(ctx, sqlc.CreateAppParams{HoldAccess: m.HoldAccess, Tenant: scope.Tenant, Account: scope.Account, Name: m.Name, Mode: m.Mode, Description: m.Description, Icon: m.Icon, IconType: m.IconType, IconBackground: m.IconBackground, UseIconAsAnswerIcon: m.AnswerIcon, MaxActiveRequests: m.MaxActive})
}

func create(ctx context.Context, q *sqlc.Queries, scope domain.Scope, m domain.Metadata, model map[string]any) (string, error) {
	id, err := createAppRecord(ctx, q, scope, m)
	if err != nil {
		return "", err
	}
	scope.App = id
	token, err := code(16)
	if err != nil {
		return "", err
	}
	n, err := q.CreateAppSite(ctx, sqlc.CreateAppSiteParams{Tenant: scope.Tenant, App: id, Code: &token})
	if err != nil {
		return "", err
	}
	if n != 1 {
		return "", domain.ErrForbidden
	}
	if m.Mode == "chat" || m.Mode == "agent-chat" {
		if model == nil {
			llm, err := q.WorkspaceDefaultLLM(ctx, scope.Tenant)
			if errors.Is(err, pgx.ErrNoRows) {
				llm.ProviderName = "openai"
				llm.ModelName = "gpt-4o"
			} else if err != nil {
				return "", err
			}
			model = map[string]any{"model": map[string]any{"name": llm.ModelName, "provider": llm.ProviderName, "mode": "chat", "completion_params": map[string]any{}}}
		}
		if err := linkModel(ctx, q, scope, model); err != nil {
			return "", err
		}
	}
	return id, nil
}

func linkModel(ctx context.Context, q *sqlc.Queries, scope domain.Scope, model map[string]any) error {
	raw, err := json.Marshal(model)
	if err != nil {
		return err
	}
	id, err := q.CreateModelConfig(ctx, sqlc.CreateModelConfigParams{Tenant: scope.Tenant, App: scope.App, Account: scope.Account, Config: raw})
	if err != nil {
		return err
	}
	n, err := q.LinkModelConfig(ctx, sqlc.LinkModelConfigParams{Tenant: scope.Tenant, App: scope.App, Config: id, Account: scope.Account})
	if err == nil && n != 1 {
		return domain.ErrMissing
	}
	return err
}

func (s *Store) Update(ctx context.Context, scope domain.Scope, m domain.Patch) error {
	err := s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if app.Mode == "agent" {
			return domain.ErrForbidden
		}
		if m.UpdateIcon {
			if m.IconType == nil {
				m.IconType = app.IconType
			}
			if err := domain.ValidateIcon(m.IconType, m.Icon, m.IconBackground); err != nil {
				return err
			}
			if err := checkIcon(ctx, q, scope.Tenant, m.IconType, m.Icon); err != nil {
				return err
			}
		}
		return q.UpdateApp(ctx, sqlc.UpdateAppParams{Tenant: scope.Tenant, Account: scope.Account, App: scope.App,
			Name: m.Name, Description: m.Description, UpdateIcon: m.UpdateIcon, IconType: m.IconType, Icon: m.Icon, IconBackground: m.IconBackground,
			MaxActiveRequests: m.MaxActive, UseIconAsAnswerIcon: m.AnswerIcon})
	})
	if err == nil {
		s.updated(ctx, scope)
	}
	return err
}

func (s *Store) Remove(ctx context.Context, scope domain.Scope) error {
	err := s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		return s.removeLockedApp(ctx, q, scope, app.Mode)
	})
	if err == nil {
		s.Events.App(ctx, telemetry.AppDeleted, scope.Tenant, scope.App, "")
	}
	return err
}

func (s *Store) WorkspaceCleanupApps(ctx context.Context, tenant string) ([]string, error) {
	return sqlc.New(s.Pool).WorkspaceCleanupApps(ctx, tenant)
}

// Administrative cleanup also covers private workflow-only backing apps.
// The original application's retirement may already have removed them.
func (s *Store) RemoveWorkspaceApp(ctx context.Context, tenant, id string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		app, err := q.LockWorkspaceCleanupApp(ctx, sqlc.LockWorkspaceCleanupAppParams{Tenant: tenant, App: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return s.removeLockedApp(ctx, q, domain.Scope{Tenant: tenant, App: id, Agent: app.Agent}, app.Mode)
	})
}

func (s *Store) removeLockedApp(ctx context.Context, q *sqlc.Queries, scope domain.Scope, mode string) error {
	if err := retireAppAgents(ctx, q, scope, mode); err != nil {
		return err
	}
	if mode == "workflow" {
		if err := q.PruneAppTriggers(ctx, sqlc.PruneAppTriggersParams{Tenant: scope.Tenant, App: scope.App}); err != nil {
			return err
		}
	}
	if err := deleteAndEnqueue(ctx, q, scope.Tenant, scope.App); err != nil {
		return err
	}
	// Workflow-only backing apps cannot have a policy. Only an independently
	// managed Cloud application has a control-plane binding to remove.
	if s.Cloud {
		return q.StageNetworkCleanup(ctx, sqlc.StageNetworkCleanupParams{Tenant: scope.Tenant, App: scope.App})
	}
	return nil
}

func (s *Store) Star(ctx context.Context, scope domain.Scope, on bool) error {
	return s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if !on {
			return q.UnstarApp(ctx, sqlc.UnstarAppParams{Tenant: scope.Tenant, App: scope.App, Account: scope.Account})
		}
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		return q.StarApp(ctx, sqlc.StarAppParams{ID: id.String(), Tenant: scope.Tenant, App: scope.App, Account: scope.Account})
	})
}
