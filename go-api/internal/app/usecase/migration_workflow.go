package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

type MigratedWorkflow struct {
	ID, Status   string
	TokenCreated bool
}

func migrationContext(ctx context.Context, target migration.Target) context.Context {
	return identity.WithConsole(ctx, identity.ConsoleSubject{AccountID: target.AccountID, Workspace: identity.Workspace{ID: target.ID, Name: target.Name, Role: target.Role}})
}

// MigrateWorkflow keeps the existing DSL checks, site and draft transaction,
// private access setup and creator bindings. A preserved ID is only supplied
// to an insert. It cannot target another workspace's app for an update.
func (s *Service) MigrateWorkflow(ctx context.Context, target migration.Target, opts migration.Options, sourceID, raw string) (MigratedWorkflow, error) {
	var out MigratedWorkflow
	if err := opts.Defaults(); err != nil {
		return out, err
	}
	ctx = migrationContext(ctx, target)
	sc := domain.Scope{Tenant: target.ID, Account: target.AccountID}
	if err := s.requireImport(ctx, sc, "dsl"); err != nil {
		return out, err
	}
	pending := domain.PendingImport{Content: raw}
	out.Status = "created"
	if sourceID != "" && opts.IDStrategy == "preserve-id" {
		if uuid.Validate(sourceID) != nil {
			return out, errors.New("invalid source workflow app ID")
		}
		exists, err := s.Apps.MigrationAppExists(ctx, sc.Tenant, sourceID)
		if err != nil {
			return out, err
		}
		if exists {
			switch opts.Conflict {
			case "fail":
				return out, fmt.Errorf("app %s already exists and conflict_strategy=fail", sourceID)
			case "skip":
				return MigratedWorkflow{ID: sourceID, Status: "skipped"}, nil
			case "update":
				pending.Target = sourceID
				out.Status = "updated"
			}
		} else {
			pending.CreateID = sourceID
		}
	}
	var header struct {
		Version string `json:"version"`
		App     struct {
			Mode string `json:"mode"`
		} `json:"app"`
	}
	if err := dsl.Decode([]byte(raw), &header); err != nil {
		return out, err
	}
	if header.App.Mode != "workflow" && header.App.Mode != "advanced-chat" {
		return out, errors.New("migration requires workflow or advanced-chat DSL")
	}
	check := domain.NewImport("")
	if err := check.CheckVersion(header.Version, false); err != nil || check.Status == "pending" {
		return out, errors.New("migration requires a compatible DSL version")
	}
	result, err := s.apply(ctx, sc, pending, domain.NewImport(""), false, nil)
	if err != nil {
		return out, err
	}
	if result.AppID == nil || result.Status != "completed" && result.Status != "completed-with-warnings" {
		return out, errors.New("workflow DSL import failed")
	}
	out.ID = *result.AppID
	if opts.CreateToken {
		sc.App = out.ID
		out.TokenCreated, err = s.Apps.EnsureMigrationKey(ctx, sc)
	}
	return out, err
}
