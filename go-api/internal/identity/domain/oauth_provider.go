package domain

import "time"

const (
	ProviderCodeTTL    = 10 * time.Minute
	ProviderAccessTTL  = 12 * time.Hour
	ProviderRefreshTTL = 30 * 24 * time.Hour
)

type ProviderApplication struct {
	ClientID  string         `json:"-"`
	Secret    string         `json:"-"`
	Redirects []string       `json:"-"`
	Icon      string         `json:"app_icon"`
	Label     map[string]any `json:"app_label"`
	Scope     string         `json:"scope"`
	Auto      bool           `json:"auto_authorize"`
}

type ProviderAccount struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Email     string  `json:"email"`
	Avatar    *string `json:"avatar"`
	Language  *string `json:"interface_language"`
	Zone      *string `json:"timezone"`
	CreatedAt int64   `json:"created_at"`
	Status    string  `json:"-"`
}

type ProviderTokens struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	TokenType string `json:"token_type"`
	ExpiresIn int    `json:"expires_in"`
}

var (
	ErrProviderClient  = Reject(404, "not_found", "client_id is invalid")
	ErrProviderCode    = Reject(400, "bad_request", "invalid code")
	ErrProviderRefresh = Reject(400, "bad_request", "invalid refresh token")
	ErrProviderAccess  = Reject(401, "unauthorized", "access_token or client_id is invalid")
)
