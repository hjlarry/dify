package knowledge_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type notionFixture struct {
	tenant, actor string
	pages         []string
}

func (f notionFixture) OnlineDocuments(ctx context.Context, d provider.Dispatch, emit func(object) error) error {
	if d.Tenant != f.tenant || d.User != f.actor || d.Credentials["integration_secret"] != "private" || d.ID.String() != "langgenius/notion_datasource/notion_datasource" {
		return errors.New("wrong delegation")
	}
	for _, id := range f.pages {
		if err := emit(object{"workspace_name": "D", "workspace_id": "ns", "pages": []any{
			object{"page_id": id, "page_name": id, "type": "page", "page_icon": object{"type": "emoji", "emoji": "✨", "ignore": 1}},
			object{"type": "unsupported"},
		}}); err != nil {
			return err
		}
	}
	return nil
}
func (f notionFixture) Extract(ctx context.Context, token, page, kind string) (string, error) {
	return token + ":" + page + ":" + kind, nil
}
func (f notionFixture) LastEdited(ctx context.Context, token, page, kind string) (string, error) {
	return "2026-12-01T05:00:00Z", nil
}

func notionSource(credential string, pages ...string) object {
	rows := []object{}
	for _, id := range pages {
		rows = append(rows, object{"page_id": id, "page_name": strings.Repeat("文", 300), "type": "page", "page_icon": object{"type": "emoji", "emoji": "✨"}})
	}
	return object{"info_list": object{"data_source_type": "notion_import", "notion_info_list": []object{{"credential_id": credential, "workspace_id": "ns", "pages": rows}}}}
}

func TestNotionImportSelectionAndPreview(t *testing.T) {
	c := setup(t)
	a, b, d := uuid.NewString(), uuid.NewString(), uuid.NewString()
	f := notionFixture{c.Tenant, c.Account, []string{a, b, d}}
	c.svc.Vault, c.svc.Online, c.svc.Notion = sourceVault{}, f, f
	c.svc.NotionToken = "historical"
	credential := c.addSourceCredential("notion_datasource", c.Account, "only_me", `{"integration_secret":"private"}`, false)
	other := c.addSourceCredential("notion_datasource", uuid.NewString(), "only_me", `{"integration_secret":"hidden"}`, true)
	preview := "notion/pages/" + a + "/page/preview?credential_id="
	c.JSON("GET", preview+other, nil, 404)
	c.JSON("GET", "notion/pre-import/pages?credential_id="+other, nil, 404)
	if got := c.JSON("GET", preview+credential, nil, 200); got["content"] != "private:"+a+":page" {
		t.Fatal(got)
	}
	init := object{"data_source": notionSource(credential, a, b), "indexing_technique": "economy"}
	out := c.JSON("POST", "datasets/init", init, 200)
	original := out["documents"].([]any)
	if len(original) != 2 || len([]rune(original[0].(object)["name"].(string))) != 255 {
		t.Fatal(out)
	}
	ds := out["dataset"].(object)["id"].(string)
	check := func(mask string) {
		t.Helper()
		got := c.JSON("GET", "notion/pre-import/pages?credential_id="+credential+"&dataset_id="+ds, nil, 200)
		ws := got["notion_info"].([]any)
		if len(ws) != 1 {
			t.Fatal(got)
		}
		pages := ws[0].(object)["pages"].([]any)
		if len(pages) != 3 {
			t.Fatal(got)
		}
		for i, v := range pages {
			row := v.(object)
			if row["is_bound"] != (mask[i] == '1') || row["page_id"] != f.pages[i] || len(row["page_icon"].(object)) != 3 {
				t.Fatal(row)
			}
		}
	}
	check("110")
	path := "datasets/" + ds + "/documents"
	c.JSON("POST", path, object{"data_source": notionSource(other, b, d)}, 404)
	check("110")
	for range 2 {
		changed := c.JSON("POST", path, object{"data_source": notionSource(credential, b, d)}, 200)
		docs := changed["documents"].([]any)
		if len(docs) != 2 {
			t.Fatal(changed)
		}
		ids := map[any]bool{docs[0].(object)["id"]: true, docs[1].(object)["id"]: true}
		if !ids[original[1].(object)["id"]] || ids[original[0].(object)["id"]] {
			t.Fatal(ids)
		}
	}
	check("011")
	var ingests, purges int
	if err := c.Storage.PG.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE kind='ingest'),count(*) FILTER (WHERE kind='purge') FROM go_knowledge_jobs WHERE tenant_id=$1 AND dataset_id=$2`, c.Tenant, ds).Scan(&ingests, &purges); err != nil || ingests != 3 || purges != 1 {
		t.Fatal(ingests, purges, err)
	}
	info := original[1].(object)["data_source_info"].(object)
	if text, err := c.svc.NotionText(t.Context(), c.Tenant, info); err != nil || text != "private:"+b+":page" {
		t.Fatal(text, err)
	}
	pgtest.Exec(t, c.Storage.PG, "DELETE FROM datasource_providers WHERE id=$1", credential)
	if _, err := c.svc.NotionText(t.Context(), c.Tenant, info); !errors.Is(err, domain.ErrNotionCredential) {
		t.Fatal("fallback after revocation", err)
	}
	delete(info, "credential_id")
	if text, err := c.svc.NotionText(t.Context(), c.Tenant, info); err != nil || text != "historical:"+b+":page" {
		t.Fatal(text, err)
	}
}
