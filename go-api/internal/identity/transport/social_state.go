package transport

import (
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

const (
	socialPrefix = "account_oauth."
	socialSalt   = "account-oauth-login"
	socialTTL    = 10 * time.Minute
)

type socialContext struct {
	Invite   *string `json:"invite_token,omitempty"`
	Zone     string  `json:"timezone,omitempty"`
	Language string  `json:"language,omitempty"`
	Redirect string  `json:"redirect_url,omitempty"`
}
type socialState struct {
	Mode     string         `json:"mode"`
	Provider string         `json:"provider"`
	Nonce    string         `json:"nonce"`
	Context  *socialContext `json:"context"`
}

func (s *socialContext) validatePreferences() {
	if lang, _ := domain.LanguageZone(s.Language); lang != s.Language {
		s.Language = ""
	}
	if _, err := time.LoadLocation(s.Zone); err != nil || s.Zone == "Local" {
		s.Zone = ""
	}
}

func socialCookie(provider, nonce string) string { return "account_oauth_" + provider + "_" + nonce }
func (c Console) socialTickets() crypto.Preview {
	return crypto.Preview{Secret: c.Auth.Config.SecretKey, Timeout: socialTTL}
}

func (c Console) newSocialState(provider, mode string, context socialContext, now time.Time) (string, *http.Cookie, error) {
	var bytes [32]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", nil, err
	}
	nonce := base64.RawURLEncoding.EncodeToString(bytes[:])
	context.validatePreferences()
	payload, err := json.Marshal(socialState{Mode: mode, Provider: provider, Nonce: nonce, Context: &context})
	if err != nil {
		return "", nil, err
	}
	ticket, err := c.socialTickets().SealTicket(socialSalt, payload, now)
	if err != nil {
		return "", nil, err
	}
	return socialPrefix + ticket, &http.Cookie{Name: socialCookie(provider, nonce), Value: nonce, HttpOnly: true, Secure: c.Auth.Config.SecureCookies(), SameSite: http.SameSiteLaxMode, Path: "/", MaxAge: int(socialTTL.Seconds())}, nil
}

func (c Console) readSocialState(r *http.Request, provider, state string, now time.Time) (socialState, error) {
	var s socialState
	if signed, protected := strings.CutPrefix(state, socialPrefix); protected {
		raw, err := c.socialTickets().OpenTicket(socialSalt, signed, now)
		if err != nil || json.Unmarshal(raw, &s) != nil || s.Nonce == "" || s.Context == nil || s.Provider != provider || s.Mode != "console" && s.Mode != "end_user" {
			return socialState{}, domain.Reject(400, "invalid_param", "Invalid or expired Account OAuth state.")
		}
		cookie, err := r.Cookie(socialCookie(provider, s.Nonce))
		if err != nil || !hmac.Equal([]byte(cookie.Value), []byte(s.Nonce)) {
			return socialState{}, domain.Reject(400, "invalid_param", "OAuth state does not match this browser.")
		}
	} else {
		// Only pre-upgrade Console attempts may lack a signed state.
		for _, cookie := range r.Cookies() {
			if strings.HasPrefix(cookie.Name, socialCookie(provider, "")) {
				return socialState{}, domain.Reject(400, "invalid_param", "Missing or invalid OAuth state.")
			}
		}
		s = socialState{Mode: "console", Provider: provider, Context: &socialContext{}}
		data, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(state, "="))
		if err == nil && json.Unmarshal(data, s.Context) != nil {
			s.Context = &socialContext{}
		}
	}
	s.Context.validatePreferences()
	return s, nil
}

func (s socialState) clear(w http.ResponseWriter) {
	if s.Nonce != "" {
		http.SetCookie(w, &http.Cookie{Name: socialCookie(s.Provider, s.Nonce), Path: "/", MaxAge: -1, Expires: time.Unix(0, 0).UTC()})
	}
}
