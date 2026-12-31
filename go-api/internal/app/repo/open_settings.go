package repo

import (
	"context"
	"encoding/json"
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
	var notify bool
	err := s.withApp(ctx, sc, func(q *sqlc.Queries, a sqlc.LockAppRow) error {
		if a.Mode != change.Mode || a.Status != "normal" {
			return domain.ErrMissing
		}
		if a.Mode == "agent" {
			if err := lockBoundAgent(ctx, q, sc, change.AgentID); err != nil {
				return err
			}
		}
		current, err := readSettings(ctx, q, sc, a.Mode)
		if err != nil {
			return err
		}
		api, site := change.APIEnabled, change.SiteEnabled
		if !current.Ready && (api != nil && *api || site != nil && *site) {
			return domain.ErrAgentNotPublished
		}
		toggled := api != nil && *api != current.APIEnabled || site != nil && *site != current.SiteEnabled
		notify = change.Info != nil || toggled && !change.InitializingAccess
		if toggled {
			err = q.UpdateApp(ctx, sqlc.UpdateAppParams{Tenant: sc.Tenant, App: sc.App, Account: sc.Account, EnableApi: api, EnableSite: site})
			if err != nil {
				return err
			}
		}
		var result domain.View
		if change.Site != nil || change.RotateSite {
			result, err = writeSite(ctx, q, sc, change)
			if err != nil {
				return err
			}
		}
		if change.Info != nil {
			if err = writeOpenInfo(ctx, q, sc, change, current.Info); err != nil {
				return err
			}
		}
		if toggled || result != nil || change.Info != nil {
			current, err = readSettings(ctx, q, sc, a.Mode)
			current.SiteResult = result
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
	if notify {
		s.updated(ctx, sc)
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
	return agentWriteError(err)
}

func agentWriteError(err error) error {
	var conflict *pgconn.PgError
	if errors.As(err, &conflict) && conflict.Code == "23505" && conflict.ConstraintName == "agents_tenant_id_key" {
		return domain.ErrAgentNameConflict
	}
	return err
}

func writeSite(ctx context.Context, q *sqlc.Queries, sc domain.Scope, c domain.SettingsChange) (domain.View, error) {
	site, err := q.LockSiteSettings(ctx, sqlc.LockSiteSettingsParams{Tenant: sc.Tenant, App: sc.App})
	if err != nil {
		return nil, missing(err, domain.ErrMissingSite)
	}
	args := sqlc.WriteSiteSettingsParams{Tenant: sc.Tenant, App: sc.App, Site: site.Site, Account: sc.Account}
	if p := c.Site; p != nil {
		stored := domain.View{}
		if site.Icon != nil {
			stored["icon"] = *site.Icon
		}
		if site.IconType != nil {
			stored["icon_type"] = *site.IconType
		}
		if err = verifyChangedIcon(ctx, q, sc.Tenant, stored, p.IconType, p.Icon); err != nil {
			return nil, err
		}
		args.Title = p.Title
		args.IconType = p.IconType
		args.Icon = p.Icon
		args.IconBackground = p.IconBackground
		args.Description = p.Description
		args.DefaultLanguage = p.DefaultLanguage
		args.ChatColorTheme = p.Theme
		args.ChatColorThemeInverted = p.Inverted
		args.CustomizeDomain = p.CustomDomain
		args.Copyright = p.Copyright
		args.PrivacyPolicy = p.Privacy
		args.InputPlaceholder = p.Placeholder
		args.CustomDisclaimer = p.Disclaimer
		args.CustomizeTokenStrategy = p.Strategy
		args.PromptPublic = p.PromptPublic
		args.ShowWorkflowSteps = p.ShowSteps
		args.UseIconAsAnswerIcon = p.AnswerIcon
	}
	for range 3 {
		if c.RotateSite {
			token, err := code(16)
			if err != nil {
				return nil, err
			}
			args.NewCode = &token
		}
		row, err := q.WriteSiteSettings(ctx, args)
		if c.RotateSite && errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, missing(err, domain.ErrMissingSite)
		}
		var result domain.View
		if err = json.Unmarshal(row, &result); err != nil {
			return nil, err
		}
		return result, nil
	}
	return nil, errors.New("site code collision")
}

func lockBoundAgent(ctx context.Context, q *sqlc.Queries, sc domain.Scope, expected string) error {
	id, err := q.LockOpenAgent(ctx, sqlc.LockOpenAgentParams{Tenant: sc.Tenant, App: sc.App})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if id != expected {
		return domain.ErrMissing
	}
	return nil
}
