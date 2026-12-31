package adapter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

const siteVerify = "https://challenges.cloudflare.com/turnstile/v0/siteverify"

type Turnstile struct {
	secret string
	hosts  []string
	client *http.Client
}

func NewTurnstile(secret, allowed string) *Turnstile {
	client := outbound.NewRequestClient(outbound.Timeouts{Total: 5 * time.Second, Connect: 3 * time.Second})
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	v := &Turnstile{secret: strings.TrimSpace(secret), client: client}
	for host := range strings.SplitSeq(allowed, ",") {
		if host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), "."); host != "" {
			v.hosts = append(v.hosts, host)
		}
	}
	return v
}

func (v *Turnstile) Verify(ctx context.Context, token, ip, action string) error {
	token = strings.TrimSpace(token)
	if token == "" || utf8.RuneCountInString(token) > 2048 {
		return domain.ErrHumanVerification
	}
	if v.secret == "" || len(v.hosts) == 0 {
		return domain.ErrVerificationUnavailable
	}
	values := url.Values{"secret": {v.secret}, "response": {token}}
	if ip != "" {
		values.Set("remoteip", ip)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, siteVerify, strings.NewReader(values.Encode()))
	if err != nil {
		return domain.ErrVerificationUnavailable
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := v.client.Do(req)
	if err != nil {
		return domain.ErrVerificationUnavailable
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return domain.ErrVerificationUnavailable
	}
	var out struct {
		Success *bool    `json:"success"`
		Action  string   `json:"action"`
		Host    string   `json:"hostname"`
		Codes   []string `json:"error-codes"`
	}
	const maxBody = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil || len(raw) > maxBody || json.Unmarshal(raw, &out) != nil || out.Success == nil {
		return domain.ErrVerificationUnavailable
	}
	if !*out.Success {
		if len(out.Codes) == 0 {
			return domain.ErrVerificationUnavailable
		}
		for _, code := range out.Codes {
			switch code {
			case "bad-request", "invalid-input-response", "missing-input-response", "timeout-or-duplicate":
			default:
				return domain.ErrVerificationUnavailable
			}
		}
		return domain.ErrHumanVerification
	}
	if out.Action != action {
		return domain.ErrHumanVerification
	}
	host := strings.Trim(strings.ToLower(out.Host), ".")
	for _, allowed := range v.hosts {
		if host == allowed || strings.HasSuffix(host, "."+allowed) {
			return nil
		}
	}
	return domain.ErrHumanVerification
}
