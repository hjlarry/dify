package transport

import (
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/google/uuid"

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
		sc.Agent = change.AgentID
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

func (a API) keyScope(r *http.Request, s domain.Scope, kind string) (domain.Scope, domain.SettingsChange, error) {
	if raw := r.PathValue("agent"); raw != "" {
		agent, err := uuid.Parse(raw)
		if err != nil {
			return s, domain.SettingsChange{}, domain.ErrMissing
		}
		s.Agent = agent.String()
		s.App, err = a.Service.Apps.AgentApplication(r.Context(), s.Tenant, s.Agent)
		if errors.Is(err, domain.ErrMissing) {
			return s, domain.SettingsChange{}, identity.Reject(404, "not_found", "Agent not found.")
		}
		if err != nil {
			return s, domain.SettingsChange{}, err
		}
	}
	change, err := a.Service.ConsoleSetting(r.Context(), s, kind, r.Method != "GET")
	if err != nil {
		return s, domain.SettingsChange{}, err
	}
	if s.Agent != "" && change.AgentID != s.Agent {
		return s, domain.SettingsChange{}, domain.ErrMissing
	}
	s.Agent = change.AgentID
	return s, change, nil
}

func (a API) agentAccess(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	s, change, err := a.keyScope(r, s, "agent_api")
	if err != nil {
		return err
	}
	var state domain.OpenSettings
	if r.Method == "POST" {
		var in struct {
			Enabled *bool `json:"enable_api"`
		}
		if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
			return nil
		}
		if in.Enabled == nil {
			return domain.ErrInvalid
		}
		change.APIEnabled = in.Enabled
		state, err = a.Service.Apps.WriteSettings(r.Context(), s, change)
	} else {
		state, err = a.Service.Apps.OpenSettings(r.Context(), s, "agent")
	}
	if err != nil {
		return err
	}
	base, _ := a.appURLs(r)
	httpserver.WriteJSON(w, 200, domain.View{
		"enabled": state.APIEnabled && state.Ready, "access_ready": state.Ready, "streaming_only": true,
		"service_api_base_url": base, "chat_endpoint": base + "/chat-messages", "stop_endpoint": base + "/chat-messages/{task_id}/stop",
		"conversations_endpoint": base + "/conversations", "messages_endpoint": base + "/messages", "files_upload_endpoint": base + "/files/upload",
		"parameters_endpoint": base + "/parameters", "info_endpoint": base + "/info", "meta_endpoint": base + "/meta",
		"api_rpm": state.RPM, "api_rph": state.RPH, "api_key_count": state.KeyCount,
	})
	return nil
}
