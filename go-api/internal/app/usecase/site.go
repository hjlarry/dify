package usecase

import (
	"context"
	"errors"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	file "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	uploads "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func (s *Service) SharedSite(ctx context.Context, user identity.WebSubject, files uploads.Files) (domain.View, error) {
	data, err := s.Apps.SharedSite(ctx, user.WebApp)
	if err != nil {
		return nil, err
	}
	return s.siteView(ctx, user, data, files)
}

// A form link is bound to an app by its recipient record. It can outlive
// website publication and must not identify the browser as the run owner.
func (s *Service) FormSite(ctx context.Context, tenant, app string, files uploads.Files) (domain.View, error) {
	data, err := s.Apps.SiteByApp(ctx, tenant, app)
	if errors.Is(err, identity.ErrWebMissing) {
		return nil, identity.Reject(403, "forbidden", "Forbidden")
	}
	if err != nil {
		return nil, err
	}
	return s.siteView(ctx, identity.WebSubject{WebApp: identity.WebApp{Tenant: tenant, App: app}}, data, files)
}

func (s *Service) siteView(ctx context.Context, user identity.WebSubject, data domain.Site, files uploads.Files) (domain.View, error) {
	features, err := s.Auth.WorkspaceFeatures(ctx, user.Tenant)
	if err != nil {
		return nil, err
	}
	site := data.Settings
	site["icon_url"] = nil
	if icon, _ := site["icon"].(string); site["icon_type"] == "image" && icon != "" {
		u, err := files.Store.Upload(ctx, user.Tenant, icon)
		if errors.Is(err, file.ErrFile) {
			site["icon_type"], site["icon"], site["icon_background"] = "emoji", "🤖", "#FFEAD5"
		} else if err != nil {
			return nil, err
		} else {
			url, err := files.URL(u.ID, "file", false)
			if err != nil {
				return nil, err
			}
			site["icon_url"] = url
		}
	}
	if s.Auth.Config.Edition == "CLOUD" && features["webapp_copyright_enabled"] != true {
		site["copyright"], site["input_placeholder"] = nil, nil
	}
	replace := features["can_replace_logo"] == true
	var custom domain.View
	if replace {
		custom = domain.View{"remove_webapp_brand": data.Custom.HideBrand, "replace_webapp_logo": nil}
		if data.Custom.Logo != "" {
			custom["replace_webapp_logo"] = strings.TrimRight(files.BaseURL, "/") + "/files/workspaces/" + user.Tenant + "/webapp-logo"
		}
	}
	var visitor any
	if user.User != "" {
		visitor = user.User
	}
	return domain.View{"app_id": user.App, "mode": data.Mode, "end_user_id": visitor, "enable_site": data.Enabled, "site": site, "plan": data.Plan, "can_replace_logo": replace, "custom_config": custom, "model_config": nil}, nil
}

// The Service API reads the app's site settings even when the browser
// site is disabled. No web passport or Console-only configuration is exposed.
func (s *Service) PublicSite(ctx context.Context, sub identity.ServiceSubject, files uploads.Files) (domain.View, error) {
	site, err := s.Apps.SiteByApp(ctx, sub.TenantID, sub.AppID)
	if errors.Is(err, identity.ErrWebMissing) {
		return nil, identity.Reject(403, "forbidden", "You don't have the permission to access the requested resource. It is either read-protected or not readable by the server.")
	}
	if err != nil {
		return nil, err
	}
	settings := site.Settings
	delete(settings, "prompt_public")
	if err := SetIconURL(ctx, sub.TenantID, settings, files); err != nil {
		return nil, err
	}
	return settings, nil
}

// SetIconURL signs only uploads belonging to the viewer's workspace.
// The Console and public site schemas require an explicit null for emoji,
// missing files and references to an upload outside that workspace.
func SetIconURL(ctx context.Context, tenant string, item domain.View, files uploads.Files) error {
	text := func(value any) string {
		if ptr, ok := value.(*string); ok && ptr != nil {
			return *ptr
		}
		v, _ := value.(string)
		return v
	}
	item["icon_url"] = nil
	id := text(item["icon"])
	if !strings.EqualFold(text(item["icon_type"]), "image") || id == "" {
		return nil
	}
	u, err := files.Store.Upload(ctx, tenant, id)
	if errors.Is(err, file.ErrFile) {
		return nil
	}
	if err != nil {
		return err
	}
	url, err := files.URL(u.ID, "file", false)
	if err != nil {
		return err
	}
	item["icon_url"] = url
	return nil
}
