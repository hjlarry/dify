package knowledge_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type notionGrants struct{ t *testing.T }

func (f notionGrants) BindNotion(ctx context.Context, g domain.NotionGrant) (domain.NotionBinding, error) {
	if g.Internal == "" && (g.Client != "app" || g.Secret != "private" || g.Code != "test code" || g.Redirect != "/console/api/oauth/data-source/callback/notion") {
		f.t.Error("unexpected code exchange")
	}
	return domain.NotionBinding{Token: "secret-value", Workspace: object{"workspace_name": "demo", "access_token": "hidden", "total": 1, "pages": []object{{"type": "page", "page_name": "a", "page_id": "p", "page_icon": object{"type": "emoji", "emoji": "✨", "unexpected": "hidden"}, "parent_id": "root"}}}}, nil
}
func (f notionGrants) SyncNotion(ctx context.Context, b domain.NotionBinding) (object, error) {
	if b.Token != "secret-value" {
		f.t.Error("token mismatch")
	}
	return object{"workspace_name": "new", "pages": []any{}, "total": 0}, nil
}

func TestLegacyNotionBindings(t *testing.T) {
	c := setup(t)
	cfg := &c.svc.NotionOAuth
	cfg.Gateway, cfg.ClientID, cfg.ClientSecret, cfg.Internal = notionGrants{t}, "app", "private", false
	ctx := t.Context()
	const base = "oauth/data-source/"
	const integrations = "data-source/integrates"
	list := func() []any { t.Helper(); return c.JSON("GET", integrations, nil, 200)["data"].([]any) }
	if len(list()) != 0 {
		t.Fatal("empty workspace")
	}
	c.JSON("GET", base+"unknown", nil, 400)
	c.JSON("GET", base+"binding/notion", nil, 400)
	if got := c.JSON("GET", base+"notion", nil, 200)["data"]; got != "https://api.notion.com/v1/oauth/authorize?client_id=app&response_type=code&redirect_uri=%2Fconsole%2Fapi%2Foauth%2Fdata-source%2Fcallback%2Fnotion&owner=user" {
		t.Fatal(got)
	}
	for range 2 {
		c.JSON("GET", base+"binding/notion?code=test%20code", nil, 200)
	}
	values := list()
	b, _ := json.Marshal(values)
	if len(values) != 1 || strings.Contains(string(b), "secret-value") || strings.Contains(string(b), "hidden") {
		t.Fatal("binding list leaked a token or duplicated rows")
	}
	v := values[0].(object)
	if v["is_bound"] != true || v["disabled"] != false || v["link"] != "/console/api/oauth/data-source/notion" || v["source_info"].(object)["pages"].([]any)[0].(object)["page_icon"].(object)["emoji"] != "✨" {
		t.Fatal("listing contract")
	}
	id := v["id"].(string)
	path := integrations + "/" + id + "/"
	sync := base + "notion/" + id + "/sync"
	c.JSON("PATCH", path+"enable", nil, 400)
	c.JSON("PATCH", path+"delete", nil, 400)
	c.JSON("PATCH", integrations+"/"+uuid.NewString()+"/disable", nil, 404)
	if err := c.svc.Store.ToggleNotionBinding(ctx, uuid.NewString(), id, "disable"); !errors.Is(err, domain.ErrBindingMissing) {
		t.Fatal("cross-tenant change", err)
	}
	old, err := c.svc.Store.ReadNotionBinding(ctx, c.Tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	c.JSON("GET", sync, nil, 200)
	if len(list()[0].(object)["source_info"].(object)["pages"].([]any)) != 0 {
		t.Fatal("sync")
	}
	if err = c.svc.Store.SyncNotionBinding(ctx, c.Tenant, old, object{}); !errors.Is(err, domain.ErrBindingMissing) {
		t.Fatal("stale sync", err)
	}
	c.JSON("PATCH", path+"disable", nil, 200)
	if len(list()) != 0 {
		t.Fatal("disabled still listed")
	}
	c.JSON("GET", sync, nil, 400)
	c.JSON("PATCH", path+"disable", nil, 400)
	c.JSON("PATCH", path+"enable", nil, 200)
	c.JSON("PATCH", path+"disable", nil, 200)
	cfg.Internal, cfg.InternalSecret = true, ""
	if out := c.JSON("GET", base+"notion", nil, 400); out["error"] != "Internal secret is not set" {
		t.Fatal(out)
	}
	cfg.InternalSecret = "secret-value"
	if got := c.JSON("GET", base+"notion", nil, 200)["data"]; got != "internal" || list()[0].(object)["id"] != id {
		t.Fatal("rebind")
	}
	pgtest.Exec(t, c.Storage.PG, `UPDATE tenant_account_joins SET role='editor' WHERE account_id=$1`, c.Account)
	c.JSON("GET", integrations, nil, 403)
	c.JSON("GET", base+"notion", nil, 403)
	c.JSON("PATCH", path+"disable", nil, 403)
}

func TestNotionCodeRedirect(t *testing.T) {
	c := setup(t)
	c.Auth.Config.ConsoleWebURL = "https://studio.example/home?target=settings#fragment"
	for query, want := range map[string]string{"code=aa%26b&error=ignored": "code=aa%26b", "": "error=Access%20denied", "error=user+refused": "error=user%20refused"} {
		r, err := http.NewRequestWithContext(t.Context(), "GET", c.URL+"/console/api/oauth/data-source/callback/notion?"+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		client := http.Client{CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != 302 || res.Header.Get("Location") != "https://studio.example/home?target=settings&type=notion&"+want+"#fragment" {
			t.Fatal(res.StatusCode, res.Header.Get("Location"))
		}
	}
}
