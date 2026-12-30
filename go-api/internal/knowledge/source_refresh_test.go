package knowledge_test

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestDatasourceRefreshDuringImport(t *testing.T) {
	ctx := t.Context()
	var count, dispatched atomic.Int32
	runtimeUser := uuid.NewString()
	var intervene atomic.Value
	intervene.Store(func() {})
	var actor atomic.Value
	c := withSources(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Path == "dispatch/datasource/get_online_document_pages" {
			data := call.Body["data"].(object)
			if call.Body["user_id"] != runtimeUser || data["credentials"].(object)["integration_secret"] != "private-rotated" || data["datasource"] != "pages" {
				t.Error("incorrect invocation actor or refreshed credential")
			}
			dispatched.Add(1)
			mock.Send(w, object{"result": []any{}})
			return
		}
		if call.Path != "dispatch/oauth/refresh_credentials" {
			t.Error(call.Path)
			return
		}
		data := call.Body["data"].(object)
		if call.Body["user_id"] != actor.Load() || call.Identifier != "langgenius/notion_datasource:1.0@abc" || data["redirect_uri"] != "/console/api/"+sourceOAuth+"callback" || data["credentials"].(object)["refresh_token"] != "private-old" || data["system_credentials"].(object)["client_secret"] != "abc12345" {
			t.Error("refresh identity or unsealing")
		}
		count.Add(1)
		intervene.Load().(func())()
		mock.Send(w, object{"credentials": object{"integration_secret": "private-rotated", "refresh_token": "private-next"}, "expires_at": time.Now().Add(time.Hour).Unix()})
	})
	enableSourceClient(c)
	actor.Store(c.Account)
	c.svc.Notion = notionFixture{}
	p, _ := domain.LookupSource("notion_datasource")
	seal := func(token string) string {
		v, err := c.svc.Vault.Encrypt(ctx, c.Tenant, provider.Credentials{"integration_secret": token, "refresh_token": "private-old"}, []string{"integration_secret", "refresh_token"})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	old := seal("expired")
	id := c.addSourceCredential(p.Name, c.Account, "only_me", old, false)
	info := object{"credential_id": id, "type": "page", "notion_page_id": "a"}
	reset := func() {
		pgtest.Exec(t, c.Storage.PG, `UPDATE datasource_providers SET auth_type='oauth2',encrypted_credentials=$2,expires_at=$3 WHERE id=$1`, id, old, time.Now().Unix()+50)
	}
	read := func() (string, error) { return c.svc.NotionText(ctx, c.Tenant, info) }
	a := domain.Scope{Tenant: c.Tenant, Account: c.Account, Dataset: uuid.NewString()}
	reset()
	call := usecase.DatasourceInvocation{Provider: notionID, Name: "pages", Kind: "online_document", Operation: provider.DocumentPages, Credential: id, Input: object{}}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if err := c.svc.InvokeDatasource(ctx, c.Tenant, runtimeUser, call, func(object) error { return nil }); err != nil {
				t.Error(err)
			}
		})
	}
	for i := range 12 {
		wg.Go(func() {
			var text string
			var err error
			if i%2 == 0 {
				text, err = read()
			} else {
				text, err = c.svc.PreviewNotion(ctx, a, id, "a", "page")
			}
			if err != nil || text != "private-rotated:a:page" {
				t.Error("unexpected credential", err)
			}
		})
	}
	wg.Wait()
	key := "oauth:credential-refresh:datasource:" + c.Tenant + ":" + id
	latest, err := c.svc.Store.SourceCredential(ctx, a, p, id, false)
	if count.Load() != 1 || dispatched.Load() != 6 || err != nil || c.Storage.Redis.Exists(ctx, key).Val() != 0 || latest.NeedsRefresh() || strings.Contains(latest.Sealed, "private-") {
		t.Fatal("refresh state", err, count.Load())
	}
	reset()
	replacement := seal("renewed")
	intervene.Store(func() {
		if _, err := c.Storage.PG.Exec(ctx, `UPDATE datasource_providers SET encrypted_credentials=$2,expires_at=-1 WHERE id=$1`, id, replacement); err != nil {
			t.Error(err)
		}
	})
	if got, err := read(); err != nil || got != "renewed:a:page" {
		t.Fatal("overwrote reauthorization", err)
	}
	reset()
	intervene.Store(func() {
		if err := c.Storage.Redis.Set(ctx, key, "other", time.Minute).Err(); err != nil {
			t.Error(err)
		}
	})
	if _, err := read(); !errors.Is(err, domain.ErrSourceChanged) || c.Storage.Redis.Get(ctx, key).Val() != "other" {
		t.Fatal("lease loss", err)
	}
	c.Storage.Redis.Del(ctx, key)
	latest, err = c.svc.Store.SourceCredential(ctx, a, p, id, false)
	if err != nil || !latest.NeedsRefresh() {
		t.Fatal("wrote after losing lease", err)
	}
	intervene.Store(func() {
		if _, err := c.Storage.PG.Exec(ctx, `UPDATE datasource_providers SET user_id=$2 WHERE id=$1`, id, uuid.NewString()); err != nil {
			t.Error(err)
		}
	})
	if _, err := c.svc.PreviewNotion(ctx, a, id, "a", "page"); !errors.Is(err, domain.ErrNotionCredential) {
		t.Fatal("revoked while refreshing", err)
	}
}
