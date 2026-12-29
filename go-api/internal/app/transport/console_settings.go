package transport

import (
	"net/http"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) consoleSetting(path, kind string) action {
	return func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		change, err := a.Service.ConsoleSetting(r.Context(), sc, kind, true)
		if err != nil {
			return err
		}
		switch path {
		case "site/access-token-reset":
			change.RotateSite = true
		case "site":
			var site domain.SitePatch
			if !httpserver.DecodeJSON(w, r, &site, bodyLimit) {
				return nil
			}
			if !validConsoleSite(&site) {
				return domain.ErrInvalid
			}
			change.Site = &site
		case "api-enable", "site-enable":
			var input struct {
				API  *bool `json:"enable_api"`
				Site *bool `json:"enable_site"`
			}
			if !httpserver.DecodeJSON(w, r, &input, bodyLimit) {
				return nil
			}
			if path == "api-enable" {
				if input.API == nil {
					return domain.ErrInvalid
				}
				change.APIEnabled = input.API
			} else {
				if input.Site == nil {
					return domain.ErrInvalid
				}
				change.SiteEnabled = input.Site
			}
		}
		settings, err := a.Service.Apps.WriteSettings(r.Context(), sc, change)
		if err != nil {
			return err
		}
		if settings.SiteResult != nil {
			httpserver.WriteJSON(w, 200, settings.SiteResult)
			return nil
		}
		return a.detail(w, r, sc)
	}
}

func validConsoleSite(p *domain.SitePatch) bool {
	if p.DefaultLanguage != nil {
		lang, ok := identity.SupportedLanguage(*p.DefaultLanguage)
		if !ok {
			return false
		}
		p.DefaultLanguage = &lang
	}
	if p.Strategy != nil && *p.Strategy != "must" && *p.Strategy != "allow" && *p.Strategy != "not_allow" {
		return false
	}
	for _, s := range []*string{p.Title, p.IconType, p.Icon, p.IconBackground, p.Theme, p.CustomDomain, p.Copyright, p.Privacy, p.Placeholder} {
		if s != nil && utf8.RuneCountInString(*s) > 255 {
			return false
		}
	}
	return true
}
