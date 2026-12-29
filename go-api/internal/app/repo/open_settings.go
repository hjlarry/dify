package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Recheck the selected mode and bound identity under the same locks as
// the write. An Agent publish must not race a decision to enable access.
func (s *Store) WriteSettings(ctx context.Context, sc domain.Scope, change domain.SettingsChange) (domain.OpenSettings, error) {
	var out domain.OpenSettings
	err := s.withApp(ctx, sc, func(q *sqlc.Queries, a sqlc.LockAppRow) error {
		if a.Mode != change.Mode || a.Status != "normal" {
			return domain.ErrMissing
		}
		if a.Mode == "agent" {
			id, err := q.LockOpenAgent(ctx, sqlc.LockOpenAgentParams{Tenant: sc.Tenant, App: sc.App})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if id != change.AgentID {
				return domain.ErrMissing
			}
		}
		current, err := readSettings(ctx, q, sc, a.Mode)
		if err != nil {
			return err
		}
		if enabled := change.APIEnabled; enabled != nil {
			if *enabled && !current.Ready {
				return domain.ErrAgentNotPublished
			}
			if *enabled != current.APIEnabled {
				if err = q.UpdateApp(ctx, sqlc.UpdateAppParams{Tenant: sc.Tenant, App: sc.App, Account: sc.Account, EnableApi: enabled}); err != nil {
					return err
				}
				current.APIEnabled = *enabled
			}
		}
		if change.Info != nil {
			if err = writeOpenInfo(ctx, q, sc, change, current.Info); err != nil {
				return err
			}
			current, err = readSettings(ctx, q, sc, a.Mode)
			if err != nil {
				return err
			}
		}
		out = current
		return nil
	})
	if err != nil {
		return domain.OpenSettings{}, err
	}
	return out, nil
}

func settingText(next *string, stored any) *string {
	if next != nil {
		return next
	}
	if s, ok := stored.(string); ok {
		return &s
	}
	return nil
}

func verifyChangedIcon(ctx context.Context, q *sqlc.Queries, tenant string, stored domain.View, kind, icon *string) error {
	currentType, currentID := settingText(kind, stored["icon_type"]), settingText(icon, stored["icon"])
	if currentType == nil || *currentType != "image" || currentID == nil || *currentID == "" {
		return nil
	}
	if stored["icon_type"] == "image" && stored["icon"] == *currentID {
		return nil
	}
	return checkIcon(ctx, q, tenant, currentType, currentID)
}

func writeOpenInfo(ctx context.Context, q *sqlc.Queries, sc domain.Scope, c domain.SettingsChange, stored domain.View) error {
	p := c.Info
	if err := verifyChangedIcon(ctx, q, sc.Tenant, stored, p.IconType, p.Icon); err != nil {
		return err
	}
	args := sqlc.UpdateAppParams{Tenant: sc.Tenant, Account: sc.Account, App: sc.App,
		Name: p.Name, Description: p.Description, IconType: p.IconType,
		UpdateIcon: p.Icon != nil || p.IconBackground != nil,
		Icon:       settingText(p.Icon, stored["icon"]), IconBackground: settingText(p.IconBackground, stored["icon_background"]),
		MaxActiveRequests: p.MaxActive, UseIconAsAnswerIcon: p.AnswerIcon}
	if err := q.UpdateApp(ctx, args); err != nil {
		return err
	}
	if c.Mode != "agent" || c.AgentID == "" {
		return nil
	}
	err := q.SyncOpenAgentInfo(ctx, sqlc.SyncOpenAgentInfoParams{
		Tenant: sc.Tenant, App: sc.App, Agent: c.AgentID, Account: sc.Account,
		Name: p.Name, Description: p.Description, Role: c.Role, IconType: p.IconType, Icon: p.Icon, Background: p.IconBackground})
	var conflict *pgconn.PgError
	if errors.As(err, &conflict) && conflict.Code == "23505" && conflict.ConstraintName == "agents_tenant_id_key" {
		return domain.ErrAgentNameConflict
	}
	return err
}
