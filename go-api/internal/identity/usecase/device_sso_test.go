package usecase

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

type ssoExchange struct {
	commercial.CommunityPorts
	state, status string
}

func (s *ssoExchange) SystemInfo(context.Context) (map[string]any, error) {
	return map[string]any{"License": map[string]any{"status": s.status}}, nil
}
func (s *ssoExchange) InitiateDeviceSSO(_ context.Context, state string) (string, error) {
	s.state = state
	return "https://idp.example/start", nil
}

type ssoSessions struct {
	domain.Sessions
	used map[string]bool
}

func (s *ssoSessions) ConsumeDeviceAssertion(_ context.Context, id string) (bool, error) {
	if s.used[id] {
		return false, nil
	}
	s.used[id] = true
	return true, nil
}
func (s *ssoSessions) LookupDevice(_ context.Context, code string) (*domain.DeviceState, error) {
	if code != "ABC3-DEF4" {
		return nil, nil
	}
	return &domain.DeviceState{UserCode: code, Code: "opaque", Status: domain.DevicePending, Client: "difyctl"}, nil
}

type ssoStore struct{ domain.AccountStore }

func (ssoStore) ActiveDeviceEmail(_ context.Context, email string) (bool, error) {
	return email == "taken@example.org", nil
}

func TestDeviceSSOExchange(t *testing.T) {
	ctx := t.Context()
	ee := &ssoExchange{}
	sessions := &ssoSessions{used: map[string]bool{}}
	c := &Console{Enterprise: ee, Sessions: sessions, Accounts: ssoStore{}}
	c.Config.SecretKey = "temporary"
	c.Config.ConsoleAPIURL = "https://api.example/"
	c.Config.EnterpriseEnabled = true
	for status, want := range map[string]bool{"none": false, "inactive": false, "lost": false, "expired": false, "expiring": true, "active": true} {
		ee.status = status
		if c.DeviceSSOEnabled(ctx) != want {
			t.Error(status)
		}
	}
	if _, err := c.InitiateDeviceSSO(ctx, "other"); err == nil || ee.state != "" {
		t.Fatal(err)
	}
	redirect, err := c.InitiateDeviceSSO(ctx, " abc3-def4 ")
	if err != nil || redirect != "https://idp.example/start" {
		t.Fatal(err)
	}
	state, err := crypto.VerifySharedJWT(ee.state, c.Config.SecretKey, deviceStateAudience, time.Now())
	if err != nil || state["idp_callback_url"] != "https://api.example/openapi/v1/oauth/device/sso-complete" || state["intent"] != "device_flow" || state["user_code"] != "ABC3-DEF4" || state["exp"].(float64)-state["iat"].(float64) != 900 {
		t.Fatal(err)
	}
	assertion := func(email string) string {
		tok, err := crypto.IssueSharedJWT(map[string]any{"email": email, "issuer": "idp", "user_code": "abc3-def4", "nonce": deviceRandom(16)}, c.Config.SecretKey, deviceAssertionAudience, time.Now(), time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	for _, token := range []string{"", ee.state, assertion("x@y@z"), assertion("ab @c"), assertion(strings.Repeat("m", 319) + "@x")} {
		if out, err := c.CompleteDeviceSSO(ctx, token, "", ""); err != nil || out.Grant != "" || out.ErrorCode != "sso_failed" || out.UserCode != "" {
			t.Error(err)
		}
	}
	if len(sessions.used) != 0 {
		t.Fatal("invalid assertions consumed")
	}
	tok := assertion("taken@example.org")
	if out, err := c.CompleteDeviceSSO(ctx, tok, "", ""); err != nil || out.Grant != "" || out.ErrorCode != deviceConflict {
		t.Fatal(err)
	}
	tok = assertion("new@example.org")
	if _, ok := c.DeviceApprovalContext(tok); ok {
		t.Fatal("assertion accepted as approval")
	}
	success, err := c.CompleteDeviceSSO(ctx, tok, "", "")
	if err != nil || success.Grant == "" || success.UserCode != "ABC3-DEF4" {
		t.Fatal(err)
	}
	if out, err := c.CompleteDeviceSSO(ctx, tok, "", ""); err != nil || out.Grant != "" || out.ErrorCode != "sso_failed" || out.UserCode != "ABC3-DEF4" {
		t.Fatal(err)
	}
	view, ok := c.DeviceApprovalContext(success.Grant)
	if !ok || view.UserCode != "ABC3-DEF4" || view.Email != "new@example.org" || view.Issuer != "idp" || view.CSRF == "" || view.CSRF == view.nonce || view.nonce == "" || !view.Expires.After(time.Now()) || time.Until(view.Expires) > 5*time.Minute {
		t.Fatal("incorrect approval")
	}
	data, err := json.Marshal(view)
	if err != nil || strings.Contains(string(data), view.nonce) {
		t.Fatal("exposed reservation")
	}
}
