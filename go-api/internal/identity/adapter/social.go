package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

var errSocialProfileStatus = fmt.Errorf("%w: profile request rejected", domain.ErrSocialRequest)

type socialClient struct {
	id, secret, redirect      string
	authorize, token, profile string
}

type Social struct {
	http      *http.Client
	providers map[string]socialClient
}

func NewSocial(cfg config.Console) *Social {
	client := outbound.NewRequestClient(outbound.Timeouts{Connect: 3 * time.Second, Total: 8 * time.Second})
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	s := &Social{http: client, providers: map[string]socialClient{}}
	base := strings.TrimRight(cfg.ConsoleAPIURL, "/") + "/console/api/oauth/authorize/"
	if cfg.GitHubClientID != "" && cfg.GitHubClientSecret != "" {
		s.providers["github"] = socialClient{id: cfg.GitHubClientID, secret: cfg.GitHubClientSecret, redirect: base + "github", authorize: "https://github.com/login/oauth/authorize", token: "https://github.com/login/oauth/access_token", profile: "https://api.github.com/user"}
	}
	if cfg.GoogleClientID != "" && cfg.GoogleClientSecret != "" {
		s.providers["google"] = socialClient{id: cfg.GoogleClientID, secret: cfg.GoogleClientSecret, redirect: base + "google", authorize: "https://accounts.google.com/o/oauth2/v2/auth", token: "https://oauth2.googleapis.com/token", profile: "https://www.googleapis.com/oauth2/v3/userinfo"}
	}
	return s
}

func (s *Social) AuthorizationURL(provider, state string) (string, error) {
	c, ok := s.providers[provider]
	if !ok {
		return "", domain.ErrSocialProvider
	}
	q := url.Values{"client_id": {c.id}, "redirect_uri": {c.redirect}, "state": {state}}
	if provider == "github" {
		q.Set("scope", "user:email")
	} else {
		q.Set("response_type", "code")
		q.Set("scope", "openid email")
	}
	return c.authorize + "?" + q.Encode(), nil
}

// Keep tokens and raw remote error documents out of redirects and logs.
func (s *Social) request(ctx context.Context, address string, form url.Values, authorization string, out any) error {
	var body io.Reader
	method := "GET"
	if form != nil {
		method = "POST"
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return domain.ErrSocialRequest
	}
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	res, err := s.http.Do(req)
	if err != nil {
		return domain.ErrSocialRequest
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if form != nil {
			return domain.ErrSocialDenied
		}
		return errSocialProfileStatus
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return domain.ErrSocialRequest
	}
	if len(raw) > limit || json.Unmarshal(raw, out) != nil {
		return domain.ErrSocialDenied
	}
	return nil
}

func (s *Social) Identity(ctx context.Context, provider, code string) (domain.SocialIdentity, error) {
	var empty domain.SocialIdentity
	c, ok := s.providers[provider]
	if !ok {
		return empty, domain.ErrSocialProvider
	}
	if code == "" {
		return empty, domain.ErrSocialDenied
	}
	form := url.Values{"client_id": {c.id}, "client_secret": {c.secret}, "code": {code}, "redirect_uri": {c.redirect}}
	if provider == "google" {
		form.Set("grant_type", "authorization_code")
	}
	var reply struct {
		Token string `json:"access_token"`
	}
	if err := s.request(ctx, c.token, form, "", &reply); err != nil {
		return empty, err
	}
	if reply.Token == "" {
		return empty, domain.ErrSocialDenied
	}
	if provider == "github" {
		return s.github(ctx, c, "token "+reply.Token)
	}
	var user struct {
		Subject  string `json:"sub"`
		Email    string `json:"email"`
		Verified *bool  `json:"email_verified"`
	}
	if err := s.request(ctx, c.profile, nil, "Bearer "+reply.Token, &user); err != nil {
		return empty, err
	}
	if user.Subject == "" || user.Email == "" || user.Verified != nil && !*user.Verified {
		return empty, domain.ErrSocialDenied
	}
	return domain.SocialIdentity{ID: user.Subject, Email: user.Email}, nil
}

func (s *Social) github(ctx context.Context, c socialClient, auth string) (domain.SocialIdentity, error) {
	var profile struct {
		ID    json.RawMessage `json:"id"`
		Login *string         `json:"login"`
		Name  string          `json:"name"`
		Email string          `json:"email"`
	}
	var empty domain.SocialIdentity
	if err := s.request(ctx, c.profile, nil, auth, &profile); err != nil {
		return empty, err
	}
	var id string
	if json.Unmarshal(profile.ID, &id) != nil {
		var n uint64
		if json.Unmarshal(profile.ID, &n) != nil || n == 0 {
			return empty, domain.ErrSocialDenied
		}
		id = strconv.FormatUint(n, 10)
	}
	if id == "" || profile.Login == nil {
		return empty, domain.ErrSocialDenied
	}
	email := profile.Email
	if email == "" {
		var list []struct {
			Email    string `json:"email"`
			Primary  bool   `json:"primary"`
			Verified *bool  `json:"verified"`
		}
		if err := s.request(ctx, "https://api.github.com/user/emails", nil, auth, &list); err == nil {
			for _, record := range list {
				if record.Email == "" || record.Verified != nil && !*record.Verified || record.Verified == nil && !record.Primary {
					continue
				}
				if email == "" || record.Primary {
					email = record.Email
				}
				if record.Primary {
					break
				}
			}
		} else if err != errSocialProfileStatus && err != domain.ErrSocialDenied {
			return empty, domain.ErrSocialRequest
		}
		if email == "" {
			email = id + "@users.noreply.github.com"
		}
	}
	return domain.SocialIdentity{ID: id, Name: profile.Name, Email: email}, nil
}
