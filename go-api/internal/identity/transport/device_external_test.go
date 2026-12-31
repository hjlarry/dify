package transport_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestDeviceExternalRecovery(t *testing.T) {
	f := openTest(t)
	c, ctx := f.auth, t.Context()
	c.Config.KnownDeviceClients = "difyctl"
	c.Config.SecretKey = "test-device"
	c.Config.ConsoleAPIURL = "https://api.example"
	s := &interruptedDevice{Sessions: c.Sessions}
	c.Sessions = s
	for _, failure := range []string{"lost", "pending", "confirmed", "unreadable", "consumed", "conflict", "reserved"} {
		v, err := c.StartDevice(ctx, "difyctl", failure, "ip", "https://api")
		if err != nil {
			t.Fatal(err)
		}
		email := failure + "@example.org"
		assertion, err := crypto.IssueSharedJWT(map[string]any{"email": email, "issuer": "idp", "user_code": v.UserCode, "nonce": failure}, c.Config.SecretKey, "api.device_flow.external_subject_assertion", time.Now(), time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		completion, err := c.CompleteDeviceSSO(ctx, assertion, "", "")
		if err != nil || completion.Grant == "" {
			t.Fatal(failure, err)
		}
		claims, ok := c.DeviceApprovalContext(completion.Grant)
		if !ok {
			t.Fatal("invalid grant")
		}
		raw, err := crypto.VerifySharedJWT(completion.Grant, c.Config.SecretKey, "api.device_flow.approval_grant", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		nonce := raw["nonce"].(string)
		key := "isolated:device_approval_grant_nonce:" + nonce
		if failure == "conflict" {
			pgtest.Exec(t, f.db, `INSERT INTO accounts(name,email,status) VALUES('new',upper($1::text),'active')`, email)
		}
		if failure == "reserved" {
			if err := f.redis.Set(key, "another"); err != nil {
				t.Error(err)
			}
		}
		approve := func() error {
			return c.ApproveExternalDevice(ctx, completion.Grant, claims.CSRF, strings.ToLower(v.UserCode))
		}
		s.failure = failure
		err = approve()
		s.failure = ""
		check := func(want string) {
			t.Helper()
			if err == nil || err.Error() != want {
				t.Fatalf("%s: want %s got %v", failure, want, err)
			}
		}
		switch failure {
		case "conflict":
			check("email_belongs_to_dify_account")
			if f.redis.Exists(key) {
				t.Fatal("claimed on conflict")
			}
			continue
		case "reserved":
			check("session_already_consumed")
			if owner, _ := f.redis.Get(key); owner != "another" {
				t.Fatal("stole nonce")
			}
			continue
		case "pending", "lost":
			if failure == "lost" {
				check("state_lost")
			} else if !errors.Is(err, errLostDeviceReply) {
				t.Fatal(err)
			}
			if f.redis.Exists(key) {
				t.Fatal("failed publication kept reservation")
			}
			if err = approve(); err != nil {
				t.Fatal(err)
			}
		case "consumed", "unreadable":
			check("approval_outcome_unknown")
		case "confirmed":
			if err != nil {
				t.Fatal(err)
			}
		}
		if got, _ := f.redis.Get(key); got != domain.OAuthDigest("oauth-device-approval\x00"+nonce) {
			t.Fatal(failure, "reservation missing")
		}
		if failure == "consumed" {
			continue
		}
		p, err := c.PollDevice(ctx, v.Code, "ip")
		if err != nil || p.Subject != "external_sso" || p.Email != email || p.Issuer != "idp" || p.Account != nil || p.Default != nil || p.Workspaces == nil || len(p.Workspaces) != 0 || !strings.HasPrefix(p.Token, "dfoe_") {
			t.Fatal(failure, "poll payload", err)
		}
	}
}
