package transport

import (
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) socialRequired(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := c.Auth.RequireInstalled(r.Context()); err != nil {
			WriteError(w, err)
			return
		}
		if !c.Auth.Config.SocialLogin {
			httpserver.WriteError(w, 403, "forbidden", "Social OAuth login is disabled.")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(w, r)
	}
}

func (c Console) startSocial(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	provider, mode := r.PathValue("provider"), q.Get("mode")
	if !q.Has("mode") {
		mode = "console"
	}
	if mode != "console" && mode != "end_user" {
		invalid(w, "Invalid login mode.")
		return
	}
	var invite *string
	if q.Has("invite_token") {
		v := q.Get("invite_token")
		invite = &v
	}
	if !c.loginMode(w, mode, invite) {
		return
	}
	if invite != nil && *invite == "" {
		invite = nil
	}
	sites := c.loginSites()
	target := q.Get("redirect_url")
	if q.Has("code_challenge") {
		if mode != "end_user" {
			invalid(w, "A portal login challenge requires End User mode.")
			return
		}
		target = sites.pkceTarget(target, q.Get("code_challenge"))
		if target == "" {
			invalid(w, "Invalid personal portal login target.")
			return
		}
	} else if mode == "end_user" {
		target, _ = sites.endUserTarget(target)
	}
	state, cookie, err := c.newSocialState(provider, mode, socialContext{Invite: invite, Zone: q.Get("timezone"), Language: q.Get("language"), Redirect: target}, time.Now())
	if err != nil {
		invalid(w, "Invalid OAuth request.")
		return
	}
	dest, err := c.Auth.Social.AuthorizationURL(provider, state)
	if err != nil {
		socialError(w, err)
		return
	}
	http.SetCookie(w, cookie)
	redirectSocial(w, dest)
}

func socialError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrSocialProvider):
		httpserver.WriteJSON(w, 400, map[string]string{"error": "Invalid provider"})
	case errors.Is(err, domain.ErrSocialClaim), errors.Is(err, domain.ErrSocialRequest):
		httpserver.WriteJSON(w, 400, map[string]string{"error": "OAuth process failed"})
	default:
		WriteError(w, err)
	}
}

func redirectSocial(w http.ResponseWriter, target string) {
	w.Header().Set("Location", target)
	w.WriteHeader(http.StatusFound)
}

func (c Console) authorizeSocial(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !q.Has("code") {
		httpserver.MissingFields(w, "code")
		return
	}
	provider := r.PathValue("provider")
	s, err := c.readSocialState(r, provider, q.Get("state"), time.Now())
	if err != nil {
		WriteError(w, err)
		return
	}
	in := s.Context
	if !c.loginMode(w, s.Mode, in.Invite) {
		return
	}
	sites := c.loginSites()
	endUser := s.Mode == "end_user"
	target, personal := sites.consoleTarget(in.Redirect), false
	if endUser {
		target, personal = sites.endUserTarget(in.Redirect)
	}
	out, err := c.Auth.CompleteSocial(r.Context(), usecase.SocialLogin{Provider: provider, Code: q.Get("code"), Zone: in.Zone, Language: in.Language, Invite: in.Invite, EndUser: endUser, IP: httpserver.RemoteIP(r), BrowserLanguage: browserLanguage(r.Header.Get("Accept-Language"))})
	if err != nil {
		message := socialMessage(err)
		if message == "" {
			socialError(w, err)
			return
		}
		s.clear(w)
		params := "message=" + url.QueryEscape(message)
		switch {
		case personal:
			target = sites.signin(params + "&is_end_user=1&redirect_url=" + url.QueryEscape(target))
		case endUser:
			target = addLoginQuery(target, "message", message)
		default:
			if errors.Is(err, domain.ErrEmailMismatch) && in.Invite != nil {
				params += "&invite_token=" + url.QueryEscape(*in.Invite)
			}
			if in.Redirect != "" {
				params += "&redirect_url=" + url.QueryEscape(target)
			}
			target = sites.signin(params)
		}
		redirectSocial(w, target)
		return
	}
	switch {
	case in.Invite != nil:
		target = strings.TrimRight(sites.console, "/") + "/signin/invite-settings?invite_token=" + url.QueryEscape(*in.Invite)
	case personal:
		token, expiry, err := c.Auth.PersonalSession(r.Context(), out.Tokens.Access)
		if err != nil {
			WriteError(w, err)
			return
		}
		c.setPersonalCookie(w, r, token, expiry)
	default:
		target = addLoginQuery(target, "oauth_new_user", strconv.FormatBool(out.NewUser))
	}
	c.tokens(w, out.Tokens)
	s.clear(w)
	redirectSocial(w, target)
}

func (c Console) setPersonalCookie(w http.ResponseWriter, r *http.Request, value string, expiry time.Time) {
	cfg := c.Auth.Config
	domain := strings.ToLower(cfg.CookieDomain)
	host := strings.ToLower((&url.URL{Host: r.Host}).Hostname())
	if host != domain && !strings.HasSuffix(host, "."+domain) {
		domain = ""
	}
	http.SetCookie(w, &http.Cookie{Name: cfg.CookieName("webapp_access_token"), Value: value, Path: "/", HttpOnly: true, Secure: cfg.SecureCookies(), SameSite: http.SameSiteLaxMode, Expires: expiry, Domain: domain})
}

func socialMessage(err error) string {
	var rejection *domain.Rejection
	switch {
	case errors.Is(err, domain.ErrSocialDenied):
		return domain.ErrSocialDenied.Error()
	case errors.Is(err, domain.ErrInvite):
		return "Invalid invitation token."
	case errors.Is(err, domain.ErrEmailMismatch):
		return "This invitation was sent to another account. Please sign in with the invited account."
	case errors.Is(err, domain.ErrWorkspaceLimit), errors.Is(err, domain.ErrWorkspaceCreationDenied):
		return "Workspace not found, please contact system admin to invite you to join in a workspace."
	case errors.Is(err, domain.ErrSeatLimit):
		return "Licensed seats limit exceeded."
	case errors.Is(err, domain.ErrLogin):
		return "Invalid email or password"
	case errors.As(err, &rejection):
		switch rejection.Code {
		case "account_not_found", "account_banned", "account_in_freeze", "email_domain_suspended", "normalized_email_already_in_use":
			return rejection.Message
		}
	}
	return ""
}

// Werkzeug matches complete tags first. If none match, a bare primary
// language can select the first supported locale for that language.
func browserLanguage(header string) string {
	weights := map[string]float64{}
	for _, part := range strings.Split(header, ",") {
		tag, values, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil {
			continue
		}
		quality := 1.0
		if raw, ok := values["q"]; ok {
			quality, err = strconv.ParseFloat(raw, 64)
			if err != nil || !(quality >= 0 && quality <= 1) {
				continue
			}
		}
		tag = strings.ReplaceAll(tag, "_", "-")
		if old, ok := weights[tag]; !ok || old < quality {
			weights[tag] = quality
		}
	}
	languages := domain.InterfaceLanguages()
	for _, primary := range []bool{false, true} {
		best, quality, exact := "", 0.0, false
		for _, lang := range languages {
			tag := strings.ToLower(lang)
			if primary {
				tag, _, _ = strings.Cut(tag, "-")
			}
			q, ok := weights[tag]
			if !ok {
				q = weights["*"]
			}
			if q > quality || q > 0 && q == quality && ok && !exact {
				best, quality, exact = lang, q, ok
			}
		}
		if best != "" {
			return best
		}
	}
	return ""
}
