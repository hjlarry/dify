package usecase

import (
	"context"
	"crypto/hmac"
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

func (c *Console) ApproveExternalDevice(ctx context.Context, grant, csrf, userCode string) error {
	claims, ok := c.DeviceApprovalContext(grant)
	if !ok {
		return domain.Reject(401, "unauthorized", "invalid_session")
	}
	wait, err := c.Sessions.Reserve(ctx, "subject_email:subject:"+claims.Email, 10, time.Hour)
	if err != nil {
		return err
	}
	if wait > 0 {
		return domain.Reject(429, "too_many_requests", "rate_limited")
	}
	if !hmac.Equal([]byte(csrf), []byte(claims.CSRF)) {
		return domain.Reject(403, "forbidden", "csrf_mismatch")
	}
	if strings.ToUpper(strings.TrimSpace(userCode)) != claims.UserCode {
		return domain.Reject(400, "bad_request", "user_code_mismatch")
	}
	state, err := c.pendingDevice(ctx, claims.UserCode)
	if err == nil {
		err = c.withDeviceApproval(ctx, state, claims.Email, claims.Issuer, func(owner string) error {
			return c.approveExternal(ctx, state, owner, claims)
		})
	}
	switch {
	case errors.Is(err, domain.ErrDeviceUnknown):
		return domain.Reject(404, "not_found", "user_code_not_pending")
	case errors.Is(err, domain.ErrDeviceResolved):
		return domain.Reject(409, "conflict", "user_code_not_pending")
	case errors.Is(err, domain.ErrDeviceStateLost):
		return domain.Reject(409, "conflict", "state_lost")
	case errors.Is(err, domain.ErrDeviceInProgress):
		return domain.Reject(409, "conflict", "approve_in_progress")
	case errors.Is(err, domain.ErrDeviceUncertain):
		return domain.Reject(503, "service_unavailable", "approval_outcome_unknown")
	}
	return err
}

func (c *Console) approveExternal(ctx context.Context, state *domain.DeviceState, owner string, claims DeviceApprovalContext) error {
	// The subject could have joined Dify while the browser displayed consent.
	if active, err := c.deviceEmailConflict(ctx, state, claims.Email); err != nil {
		return err
	} else if active {
		return domain.Reject(403, "forbidden", deviceConflict)
	}
	reservation := domain.OAuthDigest("oauth-device-approval\x00" + claims.nonce)
	ok, err := c.Sessions.ReserveDeviceApproval(ctx, claims.nonce, reservation)
	if err != nil {
		return err
	}
	if !ok {
		return domain.Reject(401, "unauthorized", "session_already_consumed")
	}
	payload := domain.DevicePayload{Subject: "external_sso", Email: claims.Email, Issuer: claims.Issuer, Workspaces: []domain.DeviceWorkspace{}}
	err = c.issueDevice(ctx, state, owner, &payload)
	if err == nil {
		slog.InfoContext(ctx, "oauth external device approved", "client", state.Client, "token_id", payload.TokenID)
	} else if !errors.Is(err, domain.ErrDeviceUncertain) {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if e := c.Sessions.ReleaseDeviceNonce(cleanup, claims.nonce, reservation); e != nil {
			slog.WarnContext(ctx, "external approval reservation release failed")
		}
	}
	return err
}
