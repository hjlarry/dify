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

func TestDatasourceDeclarations(t *testing.T) {
	d := dispatch()
	row := domain.Object{"provider": d.ID.Name, "tenant_id": d.Tenant, "plugin_id": d.ID.Plugin, "plugin_unique_identifier": d.Identifier,
		"declaration": domain.Object{"identity": domain.Object{"name": d.ID.Name}, "credentials_schema": []domain.Object{{"name": "key", "type": "secret-input", "required": true}}}}
	client, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request, c mock.Call) {
		switch c.Path {
		case "management/datasource":
			if c.Query.Get("plugin_id") != d.ID.Plugin || c.Query.Get("provider") != d.ID.Name {
				t.Error("filters")
			}
			mock.Reply(w, row)
		case "management/datasources":
			mock.Reply(w, []domain.Object{row})
		case "dispatch/datasource/validate_credentials":
			if c.Plugin != d.ID.Plugin || c.Identifier != d.Identifier || c.Body["user_id"] != d.User {
				t.Error("unpinned validation")
			}
			values := c.Body["data"].(map[string]any)["credentials"].(map[string]any)
			mock.Send(w, domain.Object{"result": values["key"] == "pass"})
		default:
			t.Error(c.Path)
		}
	})
	entries, err := client.Datasources(t.Context(), d.Tenant)
	if err != nil || len(entries) != 1 || entries[0].ID != d.ID {
		t.Fatal(entries, err)
	}
	if _, err = client.Datasources(t.Context(), dispatch().Tenant); !errors.Is(err, domain.ErrProtocol) {
		t.Fatal("mismatched tenant", err)
	}
	p, err := client.Datasource(t.Context(), d.Tenant, d.ID)
	if err != nil || p.Identifier != d.Identifier {
		t.Fatal(err)
	}
	fields, err := p.Fields("api-key")
	if err != nil || len(fields) != 1 || !fields[0].Secret {
		t.Fatal(fields, err)
	}
	if err = client.ValidateDatasource(t.Context(), d); !errors.Is(err, domain.ErrValidation) {
		t.Fatal(err)
	}
	d.Credentials = domain.Credentials{"key": "pass"}
	if err = client.ValidateDatasource(t.Context(), d); err != nil {
		t.Fatal(err)
	}
}

func TestDatasourceInvocationScope(t *testing.T) {
	d := dispatch()
	c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request, call mock.Call) {
		if call.Path != "dispatch/datasource/online_drive_browse_files" || call.Plugin != d.ID.Plugin || call.Tenant != d.Tenant || call.Body["user_id"] != d.User {
			t.Error("unexpected dispatch")
			return
		}
		data := call.Body["data"].(domain.Object)
		if len(data) != 4 || data["request"].(domain.Object)["prefix"] != "docs" || data["provider"] != d.ID.Name || data["datasource"] != "files" || data["credentials"].(domain.Object)["api_key"] != d.Credentials["api_key"] {
			t.Error("bad request")
		}
		mock.Send(w, domain.Object{"result": []any{}})
		mock.Send(w, domain.Object{"result": nil})
	})
	req := domain.DatasourceRequest{Dispatch: d, Datasource: "files", Operation: domain.DriveBrowse, Input: domain.Object{"prefix": "docs"}}
	received := 0
	emit := func(m domain.Object) error { received++; return nil }
	if err := c.InvokeDatasource(t.Context(), req, emit); !errors.Is(err, domain.ErrProtocol) || received != 1 {
		t.Fatal(received, err)
	}
	stopped := errors.New("client closed")
	if err := c.InvokeDatasource(t.Context(), req, func(domain.Object) error { return stopped }); !errors.Is(err, stopped) {
		t.Fatal(err)
	}
	req.Operation = "../other"
	if err := c.InvokeDatasource(t.Context(), req, emit); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
}
