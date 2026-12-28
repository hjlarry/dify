package adapter_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestOnlineDocumentDispatch(t *testing.T) {
	d := dispatch()
	d.App, d.Identifier = "", ""
	d.ID = domain.ID{Plugin: "langgenius/notion_datasource", Name: "notion_datasource"}
	d.Credentials = domain.Credentials{"integration_secret": "local"}
	client, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request, c mock.Call) {
		if c.Path != "dispatch/datasource/get_online_document_pages" || c.Plugin != d.ID.Plugin || c.Tenant != d.Tenant || c.Body["user_id"] != d.User {
			t.Error("dispatch scope")
			return
		}
		body := c.Body["data"].(map[string]any)
		if body["provider"] != d.ID.Name || body["datasource"] != d.ID.Name || body["credentials"].(map[string]any)["integration_secret"] != "local" || len(body["datasource_parameters"].(map[string]any)) != 0 {
			t.Error("wrong data")
			return
		}
		for _, name := range []string{"1", "2"} {
			mock.Send(w, domain.Object{"result": []domain.Object{{"workspace_id": name, "pages": []any{}}}})
		}
	})
	var got string
	err := client.OnlineDocuments(t.Context(), d, func(m domain.Object) error { got += m["workspace_id"].(string); return nil })
	if err != nil || got != "12" {
		t.Fatal(got, err)
	}
	rejected := errors.New("invalid workspace")
	if err = client.OnlineDocuments(t.Context(), d, func(domain.Object) error { return rejected }); !errors.Is(err, rejected) {
		t.Fatal(err)
	}
	bad, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request, c mock.Call) {
		mock.Send(w, domain.Object{"result": []domain.Object{{"pages": "x"}}})
	})
	if err = bad.OnlineDocuments(t.Context(), d, nil); !errors.Is(err, domain.ErrProtocol) {
		t.Fatal(err)
	}
}
