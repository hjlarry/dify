package adapter_test

import (
	"encoding/hex"
	"errors"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"net/http"
	"testing"
)

func TestPluginOAuthDispatch(t *testing.T) {
	d := dispatch()
	const redirect = "https://example.org:1234/console/api/foo"
	const query = "code=ab%20c&key=a&key=b"
	const authorization = "https://accounts.example/authorize?state=abc"
	system := domain.Credentials{"client_secret": "local-only"}
	client, _ := newClient(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		data := c.Body["data"].(domain.Object)
		if _, exists := data["credentials"]; exists || data["redirect_uri"] != redirect || data["provider"] != d.ID.Name || data["system_credentials"].(domain.Object)["client_secret"] != "local-only" || c.Plugin != d.ID.Plugin || c.Identifier != d.Identifier || c.Tenant != d.Tenant || c.Body["user_id"] != d.User {
			t.Error("unexpected OAuth dispatch")
		}
		switch c.Path {
		case "dispatch/oauth/get_authorization_url":
			mock.Send(w, domain.Object{"authorization_url": authorization})
		case "dispatch/oauth/get_credentials":
			raw, err := hex.DecodeString(data["raw_http_request"].(string))
			// Produced by EnvironBuilder and core.plugin.utils.http_parser.serialize_request in 1.21.1.
			if err != nil || string(raw) != "GET /console/api/foo?code=ab%20c&key=a&key=b HTTP/1.1\r\nHost: example.org:1234\r\n\r\n" {
				t.Error("callback reconstruction")
			}
			mock.Send(w, domain.Object{"credentials": domain.Credentials{"token": "sample"}, "metadata": domain.Object{"name": "demo"}})
		default:
			t.Error(c.Path)
		}
	})
	got, err := client.AuthorizationURL(t.Context(), d, redirect, system)
	if err != nil || got != authorization {
		t.Fatal(err)
	}
	grant, err := client.ExchangeOAuth(t.Context(), d, redirect, system, query)
	if err != nil || grant.Metadata["name"] != "demo" || grant.Credentials["token"] != "sample" || grant.ExpiresAt != -1 {
		t.Fatal("grant", err)
	}
	if _, err = client.ExchangeOAuth(t.Context(), d, redirect, system, "code=x\r\nCookie: value"); !errors.Is(err, domain.ErrProtocol) {
		t.Fatal("unsanitized request")
	}
	d.Identifier = ""
	if _, err = client.AuthorizationURL(t.Context(), d, redirect, system); !errors.Is(err, domain.ErrPluginIdentity) {
		t.Fatal("unpinned dispatch")
	}
}
