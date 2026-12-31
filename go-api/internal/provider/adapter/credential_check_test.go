package adapter_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestDetailedToolCredentialChecks(t *testing.T) {
	for _, tc := range []struct {
		kind, wire, reply, status, reason string
		retry                             bool
	}{
		{"api-key", "api_key", `{"result":true}`, "valid", "", false},
		{"oauth2", "oauth2", `{"status":"invalid","retryable":false,"reason_code":"credential_expired"}`, "invalid", "credential_expired", false},
		{"api-key", "api_key", `{"status":"temporarily_unavailable","retryable":true,"reason_code":"provider_rate_limited"}`, "temporarily_unavailable", "provider_rate_limited", true},
		{"api-key", "api_key", `{"status":"unsupported","retryable":false,"reason_code":null}`, "unsupported", "", false},
		{"api-key", "api_key", "", "unsupported", "", false},
		{"api-key", "api_key", `{"result":false}`, "", "", false},
		{"api-key", "api_key", `{"result":true,"other":"private"}`, "", "", false},
		{"api-key", "api_key", `{"status":"valid","retryable":0,"reason_code":null}`, "", "", false},
		{"api-key", "api_key", `{"status":"valid","retryable":false}`, "", "", false},
		{"api-key", "api_key", `{"status":"unrecognized","retryable":false,"reason_code":null}`, "", "", false},
		{"api-key", "api_key", `{"status":"invalid","retryable":false,"reason_code":"private"}`, "", "", false},
	} {
		d := dispatch()
		d.CredentialType = tc.kind
		client, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request, c mock.Call) {
			data, _ := c.Body["data"].(domain.Object)
			credentials, _ := data["credentials"].(domain.Object)
			if c.Path != "dispatch/tool/validate_credentials" || c.Identifier != d.Identifier || c.Tenant != d.Tenant || c.Body["user_id"] != d.User || data["provider"] != d.ID.Name || data["result_format"] != "detailed" || data["credential_type"] != tc.wire || credentials["api_key"] != d.Credentials["api_key"] {
				t.Error("wrong validation request")
			}
			if tc.reply == "" {
				_, _ = fmt.Fprintln(w, `{"code":-1,"message":"{\"error_type\":\"NotImplementedError\"}"}`)
				return
			}
			_, _ = fmt.Fprintf(w, "data: {\"code\":0,\"data\":%s}\n", tc.reply)
		})
		got, err := client.CheckTool(t.Context(), d)
		reason := ""
		if got.Reason != nil {
			reason = *got.Reason
		}
		if (tc.status == "" && !errors.Is(err, domain.ErrProtocol)) || (tc.status != "" && err != nil) || got.Status != tc.status || got.Retryable != tc.retry || reason != tc.reason {
			t.Fatalf("%s: got %+v, %v", tc.reply, got, err)
		}
	}
}

func TestRevokeOAuthGrant(t *testing.T) {
	for _, tc := range []struct{ body, status string }{
		{`{"status":"revoked","reason_code":null,"retryable":false}`, "revoked"},
		{`{"status":"failed","reason_code":"credential_revoked","retryable":false}`, "failed"},
		{`{"status":"temporarily_unavailable","reason_code":"provider_timeout","retryable":true}`, "temporarily_unavailable"},
		{"", "unsupported"},
		{`{"status":"valid","reason_code":null,"retryable":false}`, ""},
		{`{"status":"revoked","reason_code":"sensitive","retryable":false}`, ""},
		{`{"status":"revoked","retryable":false}`, ""},
	} {
		d := dispatch()
		d.Credentials = domain.Credentials{"refresh_token": "grant"}
		c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request, call mock.Call) {
			m := call.Body["data"].(domain.Object)
			if call.Path != "dispatch/oauth/revoke_credentials" || call.Identifier != d.Identifier || d.Tenant != call.Tenant || call.Body["user_id"] != d.User || m["provider"] != d.ID.Name || len(m) != 3 || m["credentials"].(domain.Object)["refresh_token"] != "grant" || m["system_credentials"].(domain.Object)["client_id"] != "client" {
				t.Error("wrong OAuth revoke request")
			}
			if tc.body == "" {
				_, _ = fmt.Fprintln(w, `{"code":-1,"message":"{\"error_type\":\"NotImplementedError\"}"}`)
				return
			}
			_, _ = fmt.Fprintf(w, "data: {\"code\":0,\"data\":%s}\n", tc.body)
		})
		got, err := c.RevokeOAuth(t.Context(), d, domain.Credentials{"client_id": "client"})
		if got.Status != tc.status || (err != nil) != (tc.status == "") {
			t.Fatal(tc, got, err)
		}
		d.Identifier = "other/plugin:1@hash"
		if _, err = c.RevokeOAuth(t.Context(), d, nil); !errors.Is(err, domain.ErrPluginIdentity) {
			t.Fatal("unrelated artifact contacted", err)
		}
	}
}
