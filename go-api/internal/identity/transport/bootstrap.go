package transport

import (
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func respond(w http.ResponseWriter, data any, err error) {
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, data)
}

func (c Console) systemFeatures(w http.ResponseWriter, r *http.Request) {
	data, err := c.Auth.SystemFeatures(r.Context())
	respond(w, data, err)
}
func (c Console) features(w http.ResponseWriter, r *http.Request) {
	s, _ := domain.Console(r.Context())
	data, err := c.Auth.WorkspaceFeatures(r.Context(), s.ID)
	respond(w, data, err)
}
func (c Console) vectorSpace(w http.ResponseWriter, r *http.Request) {
	s, _ := domain.Console(r.Context())
	data, err := c.Auth.SaaS.VectorSpace(r.Context(), s.ID, false)
	// The feature endpoint uses whole MB. The indexing worker needs the full
	// precision returned by billing to reserve storage.
	data.Size = float64(int64(data.Size))
	respond(w, data, err)
}
func (c Console) permissions(w http.ResponseWriter, r *http.Request) {
	s, _ := domain.Console(r.Context())
	q := r.URL.Query()
	data, err := c.Auth.Permissions(r.Context(), s, commercial.Resources{App: q.Get("app_id"), Dataset: q.Get("dataset_id"), Agent: q.Get("agent_id")})
	respond(w, data, err)
}

func (c Console) summary(w http.ResponseWriter, r *http.Request) {
	s, _ := domain.Console(r.Context())
	data, err := c.Auth.Summary(r.Context(), s, false)
	respond(w, data, err)
}

func (c Console) workspaces(w http.ResponseWriter, r *http.Request) {
	s, _ := domain.Console(r.Context())
	all, err := c.Auth.ListWorkspaces(r.Context(), s)
	respond(w, map[string]any{"workspaces": all}, err)
}
func (c Console) switchWorkspace(w http.ResponseWriter, r *http.Request) {
	s, _ := domain.Console(r.Context())
	var in struct {
		TenantID *string `json:"tenant_id"`
	}
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return
	}
	if in.TenantID == nil {
		httpserver.MissingFields(w, "tenant_id")
		return
	}
	id, err := uuid.Parse(*in.TenantID)
	if err != nil {
		WriteError(w, domain.ErrNotLinked)
		return
	}
	next, err := c.Auth.Accounts.Switch(r.Context(), s.AccountID, id.String())
	if err != nil {
		WriteError(w, err)
		return
	}
	s.Workspace = next
	data, err := c.Auth.Summary(r.Context(), s, true)
	respond(w, map[string]any{"result": "success", "new_tenant": data}, err)
}

func (c Console) profile(w http.ResponseWriter, r *http.Request) {
	if err := c.Auth.CheckLicense(r.Context()); err != nil {
		if rejection, ok := err.(*domain.Rejection); ok && rejection.Status == 401 {
			for _, name := range []string{"access_token", "refresh_token", "csrf_token"} {
				c.setCookie(w, name, "", 0)
			}
		}
		WriteError(w, err)
		return
	}
	c.writeProfile(w, r, true)
}

func (c Console) writeProfile(w http.ResponseWriter, r *http.Request, full bool) {
	s, _ := domain.Console(r.Context())
	p, err := c.Auth.ReadProfile(r.Context(), s, full)
	respond(w, p, err)
}

func (c Console) patchProfile(w http.ResponseWriter, r *http.Request) {
	s, _ := domain.Console(r.Context())
	var in map[string]*string
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return
	}
	if in == nil {
		invalid(w, "Expected a JSON object.")
		return
	}
	var changes domain.ProfileUpdate
	for key, v := range in {
		if v == nil || utf8.RuneCountInString(*v) > 255 || strings.ContainsRune(*v, 0) {
			invalid(w, "Invalid profile field.")
			return
		}
		switch key {
		case "name":
			n := utf8.RuneCountInString(*v)
			if n < 3 || n > 30 {
				invalid(w, "Name must contain 3 to 30 characters.")
				return
			}
			changes.Name = v
		case "avatar":
			changes.Avatar = v
		case "interface_language":
			lang, ok := domain.SupportedLanguage(*v)
			if !ok {
				invalid(w, "Invalid language.")
				return
			}
			changes.Language = &lang
		case "interface_theme":
			if *v != "light" && *v != "dark" {
				invalid(w, "Invalid theme.")
				return
			}
			changes.Theme = v
		case "timezone":
			if _, err := time.LoadLocation(*v); err != nil || *v == "" {
				invalid(w, "Invalid timezone.")
				return
			}
			changes.Zone = v
		default:
			invalid(w, "Unexpected profile field.")
			return
		}
	}
	if len(in) > 0 {
		if err := c.Auth.Accounts.UpdateProfile(r.Context(), s.AccountID, changes); err != nil {
			WriteError(w, err)
			return
		}
	}
	c.writeProfile(w, r, false)
}

func (c Console) initializeAccount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Language string `json:"interface_language"`
		Timezone string `json:"timezone"`
		Code     string `json:"invitation_code"`
	}
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return
	}
	s, _ := domain.Console(r.Context())
	language, ok := domain.SupportedLanguage(in.Language)
	if _, err := time.LoadLocation(in.Timezone); err != nil || !ok || in.Timezone == "" {
		invalid(w, "Invalid language or timezone.")
		return
	}
	if !c.Auth.Config.BillingEnabled {
		in.Code = ""
	} else if in.Code == "" {
		httpserver.WriteError(w, 400, "missing_invitation_code", "Invitation code is required.")
		return
	}
	err := c.Auth.Accounts.Initialize(r.Context(), s, language, in.Timezone, in.Code)
	respond(w, map[string]string{"result": "success"}, err)
}

func (c Console) changePassword(w http.ResponseWriter, r *http.Request) {
	if err := c.Auth.RequirePasswordLogin(r.Context()); err != nil {
		WriteError(w, err)
		return
	}
	var in struct {
		Password string `json:"password"`
		Next     string `json:"new_password"`
		Repeat   string `json:"repeat_new_password"`
	}
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return
	}
	if in.Next != in.Repeat {
		httpserver.WriteError(w, 400, "repeat_password_not_match", "New password and repeat password does not match.")
		return
	}
	if !domain.ValidPassword(in.Next) {
		httpserver.WriteError(w, 400, "invalid_account_password", "Password must contain letters and numbers, and the length must be at least 8 characters.")
		return
	}
	s, _ := domain.Console(r.Context())
	if err := c.Auth.ChangePassword(r.Context(), s.AccountID, in.Password, in.Next); err != nil {
		WriteError(w, err)
		return
	}
	c.writeProfile(w, r, false)
}

func (c Console) activateWorkspace(w http.ResponseWriter, r *http.Request) {
	id, err := c.Auth.ActivationAccount(r.Context(), c.accessToken(r), r.Header.Get("X-CSRF-Token"), c.cookie(r, "csrf_token"))
	if err != nil {
		WriteError(w, err)
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return
	}
	if strings.TrimSpace(in.Name) == "" || utf8.RuneCountInString(in.Name) > 255 {
		invalid(w, "Invalid workspace name.")
		return
	}
	result, err := c.Auth.ActivateWorkspace(r.Context(), id, strings.TrimSpace(in.Name))
	respond(w, result, err)
}

func (c Console) allWorkspaces(w http.ResponseWriter, r *http.Request) {
	if err := c.Auth.RequireAdmin(r.Context(), c.accessToken(r)); err != nil {
		WriteError(w, err)
		return
	}
	page, limit, ok := personalPagination(r, "page", 1)
	if !ok || page > 99999 {
		invalid(w, "Invalid workspace pagination.")
		return
	}
	data, total, err := c.Auth.Accounts.AllWorkspaces(r.Context(), page, limit)
	respond(w, map[string]any{"data": data, "total": total, "page": page, "limit": limit, "has_more": int64(page*limit) < total}, err)
}

func (c Console) avatarURL(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	query := r.URL.Query()
	if !query.Has("avatar") {
		invalid(w, "Avatar is required.")
		return
	}
	url, err := c.Auth.ResolveAvatar(r.Context(), sc.AccountID, query.Get("avatar"))
	respond(w, map[string]string{"avatar_url": url}, err)
}

func (c Console) banners(w http.ResponseWriter, r *http.Request) {
	if c.Auth.Config.Edition != "CLOUD" || !c.Auth.Config.ExploreBanner {
		respond(w, []domain.ExploreBanner{}, nil)
		return
	}
	language, _ := domain.LanguageZone(r.URL.Query().Get("language"))
	data, err := c.Auth.Accounts.ExploreBanners(r.Context(), language)
	respond(w, data, err)
}

func (c Console) licenseDetail(w http.ResponseWriter, r *http.Request) {
	data, err := c.Auth.LicenseDetail(r.Context())
	respond(w, data, err)
}

// The 1.21.1 registry has two modules, both entirely built in. Studio asks
// for custom schemas only. A known module with no custom entries succeeds,
// while an unknown module raises a different error from a missing parameter.
func (c Console) codeExtensions(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if !query.Has("module") {
		invalid(w, "Invalid request parameters.")
		return
	}
	module := query.Get("module")
	switch module {
	case "moderation", "external_data_tool":
		respond(w, map[string]any{"module": module, "data": []any{}}, nil)
	default:
		WriteError(w, domain.Reject(400, "invalid_param", "Extension Module "+module+" not found"))
	}
}
