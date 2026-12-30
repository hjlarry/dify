package transport_test

import (
	"context"
	"errors"
	"io"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/adapter"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type creatorReceiver struct {
	*adapter.Creators
	filename string
	data     []byte
	count    int
	fail     bool
}

func (c *creatorReceiver) Upload(_ context.Context, name string, archive io.Reader, size int64) (string, error) {
	c.count++
	c.filename = name
	var err error
	c.data, err = io.ReadAll(archive)
	if err != nil || int64(len(c.data)) != size || c.fail {
		return "", errors.New("private upstream details")
	}
	return "claim /?", nil
}

func TestCreatorsPublication(t *testing.T) {
	f := setup(t)
	receiver := &creatorReceiver{Creators: adapter.NewCreators("https://creators.example/")}
	f.apps.Creators = receiver
	path := f.workflow("workflow")
	app := strings.Split(path, "/")[2]
	f.call("POST", path+"/draft", firstDraft, 200)
	publish := func(id string, want int) map[string]any {
		t.Helper()
		return f.call("POST", "/apps/"+id+"/publish-to-creators-platform", "", want)
	}
	publish(uuid.NewString(), 404)
	if disabled := publish(app, 403); len(disabled) != 1 || disabled["error"] != "Creators Platform features are not enabled" || receiver.count != 0 {
		t.Fatal(disabled)
	}
	f.auth.Config.Creators = true
	redirect := publish(app, 200)["redirect_url"]
	if redirect != "https://creators.example?dsl_claim_code=claim+%2F%3F" || receiver.filename != "api.ifpkg" || receiver.count != 1 {
		t.Fatal(redirect, receiver.filename, receiver.count)
	}
	data, err := dsl.Unpack(receiver.data)
	if err != nil || !strings.Contains(string(data), "workflow:") || strings.Contains(string(data), "unit-secret") {
		t.Fatal(err, string(data))
	}
	item := f.call("POST", "/agent", `{"name":"我的助手"}`, 201)
	agent := item["id"].(string)
	id := item["app_id"].(string)
	access := &rosterAccess{denied: true}
	f.auth.Enterprise = access
	f.auth.Config.RBACEnabled = true
	publish(app, 403)
	if access.kind != "app" || access.id != app || access.scene != "app_import_export_dsl" {
		t.Fatal(access)
	}
	publish(id, 403)
	if access.kind != "agent" || access.id != agent || access.scene != "agent_release_and_version" || receiver.count != 1 {
		t.Fatal(access)
	}
	access.denied = false
	// A failed upload must not try issuing OAuth credentials, even with a
	// missing OAuth client. It must not expose the transport error or retry.
	receiver.fail = true
	f.auth.Config.CreatorsOAuthClient = "client"
	if failure := publish(id, 503); strings.Contains(failure["message"].(string), "private") || receiver.count != 2 {
		t.Fatal(failure)
	}
	receiver.fail = false
	pgtest.Exec(t, f.db, `INSERT INTO oauth_provider_apps(id,client_id,client_secret,app_icon,app_label,redirect_uris) VALUES(gen_random_uuid(),'client','secret','icon','{"en-US":"Demo"}','["https://client.example/callback"]')`)
	result := publish(id, 200)
	target, err := url.Parse(result["redirect_url"].(string))
	if err != nil || target.Host != "creators.example" || target.Query().Get("dsl_claim_code") != "claim /?" || receiver.filename != "agent.ifpkg" || receiver.count != 3 {
		t.Fatal(result, receiver.filename, err)
	}
	doc, _ := readExportedAgent(t, receiver.data)
	if doc.App["name"] != "我的助手" {
		t.Fatal(doc)
	}
	code := target.Query().Get("oauth_code")
	tokens, err := f.auth.Sessions.ExchangeProviderCode(t.Context(), "client", code)
	if err != nil || code == "" {
		t.Fatal(err)
	}
	account, err := f.auth.ProviderAccount(t.Context(), "client", tokens.Access)
	if err != nil || account.ID != f.account {
		t.Fatal(err)
	}
	if _, err = f.auth.Sessions.ExchangeProviderCode(t.Context(), "client", code); err == nil {
		t.Fatal("code reused")
	}
}
