package usecase

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

const (
	deviceStateAudience     = "api.sso.state_envelope"
	deviceAssertionAudience = "api.device_flow.external_subject_assertion"
	deviceApprovalAudience  = "api.device_flow.approval_grant"
	DeviceApprovalTTL       = 5 * time.Minute
	deviceConflict          = "email_belongs_to_dify_account"
)

func (c *Console) DeviceSSOEnabled(ctx context.Context) bool {
	if !c.Config.EnterpriseEnabled || c.Enterprise == nil {
		return false
	}
	info, err := c.Enterprise.SystemInfo(ctx)
	if err != nil {
		return false
	}
	status := license(info)
	return status == "active" || status == "expiring"
}

func (c *Console) InitiateDeviceSSO(ctx context.Context, userCode string) (string, error) {
	code := strings.ToUpper(strings.TrimSpace(userCode))
	if _, err := c.pendingDevice(ctx, code); err != nil {
		if errors.Is(err, domain.ErrDeviceUnknown) || errors.Is(err, domain.ErrDeviceResolved) {
			return "", domain.Reject(400, "bad_request", "invalid_user_code")
		}
		return "", err
	}
	base := strings.TrimRight(c.Config.ConsoleAPIURL, "/")
	if base == "" {
		return "", domain.Reject(502, "bad_gateway", "console_api_url_unset")
	}
	state, err := crypto.IssueSharedJWT(map[string]any{
		"redirect_url": "", "app_code": "", "intent": "device_flow", "user_code": code, "nonce": deviceRandom(16), "return_to": "",
		"idp_callback_url": base + "/openapi/v1/oauth/device/sso-complete",
	}, c.Config.SecretKey, deviceStateAudience, time.Now(), domain.DeviceTTL)
	if err != nil {
		return "", err
	}
	url, err := c.Enterprise.InitiateDeviceSSO(ctx, state)
	if errors.Is(err, commercial.ErrDeviceSSOURL) || err == nil && url == "" {
		return "", domain.Reject(502, "bad_gateway", "sso_initiate_missing_url")
	}
	if err != nil {
		return "", domain.Reject(502, "bad_gateway", "sso_initiate_failed")
	}
	slog.InfoContext(ctx, "oauth device SSO initiated")
	return url, nil
}

type DeviceApprovalContext struct {
	Email    string    `json:"subject_email"`
	Issuer   string    `json:"subject_issuer"`
	UserCode string    `json:"user_code"`
	CSRF     string    `json:"csrf_token"`
	Expires  time.Time `json:"expires_at"`
	nonce    string
}

func deviceClaim(raw map[string]any, name string, max int) string {
	value, _ := raw[name].(string)
	if utf8.RuneCountInString(value) > max {
		return ""
	}
	return value
}

// Enterprise and API sign different audiences. Only the latter may be
// presented as an approval cookie, including during a rolling upgrade.
func (c *Console) deviceClaims(token, audience string) (DeviceApprovalContext, bool) {
	raw, err := crypto.VerifySharedJWT(token, c.Config.SecretKey, audience, time.Now())
	if err != nil {
		return DeviceApprovalContext{}, false
	}
	prefix := ""
	var out DeviceApprovalContext
	if audience == deviceApprovalAudience {
		prefix = "subject_"
		out.CSRF = deviceClaim(raw, "csrf_token", 128)
		if out.CSRF == "" {
			return out, false
		}
		seconds, _ := raw["exp"].(float64)
		if value, ok := raw["exp"].(string); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil {
				return out, false
			}
			seconds = float64(n)
		}
		out.Expires = time.Unix(int64(seconds), 0).UTC()
		if out.Expires.Year() > 9999 || out.Expires.Year() < 1 {
			return out, false
		}
	}
	out.Email = deviceClaim(raw, prefix+"email", 320)
	out.Issuer = deviceClaim(raw, prefix+"issuer", 255)
	out.UserCode = deviceClaim(raw, "user_code", 32)
	out.nonce = deviceClaim(raw, "nonce", 128)
	local, host, ok := strings.Cut(out.Email, "@")
	valid := ok && local != "" && host != "" && !strings.Contains(host, "@") && strings.IndexFunc(out.Email, unicode.IsSpace) < 0
	return out, valid && strings.TrimSpace(out.Issuer) != "" && out.UserCode != "" && out.nonce != ""
}

func (c *Console) DeviceApprovalContext(token string) (DeviceApprovalContext, bool) {
	return c.deviceClaims(token, deviceApprovalAudience)
}

type DeviceSSOCompletion struct {
	Grant, ErrorCode, UserCode string
}

func (c *Console) deviceEmailConflict(ctx context.Context, state *domain.DeviceState, email string) (bool, error) {
	active, err := c.Accounts.ActiveDeviceEmail(ctx, email)
	if active {
		slog.InfoContext(ctx, "oauth external device approval rejected", "client", state.Client, "reason", deviceConflict)
	}
	return active, err
}

func (c *Console) CompleteDeviceSSO(ctx context.Context, assertion, inboundError, inboundCode string) (DeviceSSOCompletion, error) {
	if inboundError != "" {
		return DeviceSSOCompletion{ErrorCode: inboundError, UserCode: inboundCode}, nil
	}
	fail := DeviceSSOCompletion{ErrorCode: "sso_failed"}
	claims, ok := c.deviceClaims(assertion, deviceAssertionAudience)
	if !ok {
		return fail, nil
	}
	fail.UserCode = strings.ToUpper(strings.TrimSpace(claims.UserCode))
	used, err := c.Sessions.ConsumeDeviceAssertion(ctx, claims.nonce)
	if err != nil || !used {
		return fail, err
	}
	state, err := c.pendingDevice(ctx, fail.UserCode)
	if errors.Is(err, domain.ErrDeviceUnknown) || errors.Is(err, domain.ErrDeviceResolved) {
		return fail, nil
	}
	if err != nil {
		return fail, err
	}
	if active, err := c.deviceEmailConflict(ctx, state, claims.Email); err != nil {
		return fail, err
	} else if active {
		fail.ErrorCode = deviceConflict
		return fail, nil
	}
	base := strings.TrimRight(c.Config.ConsoleAPIURL, "/")
	if base == "" {
		return fail, nil
	}
	grant, err := crypto.IssueSharedJWT(map[string]any{
		"iss": base, "subject_email": claims.Email, "subject_issuer": claims.Issuer, "user_code": fail.UserCode,
		"nonce": deviceRandom(16), "csrf_token": deviceRandom(16),
	}, c.Config.SecretKey, deviceApprovalAudience, time.Now(), DeviceApprovalTTL)
	if err != nil {
		return fail, err
	}
	return DeviceSSOCompletion{Grant: grant, UserCode: fail.UserCode}, nil
}
