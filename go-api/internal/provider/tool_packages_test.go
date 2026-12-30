package provider_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func TestDiscoverToolPackages(t *testing.T) {
	const candidate = "vendor/translate"
	const installed = "vendor/installed"
	var state atomic.Int32
	var calls atomic.Int32
	makeHit := func(id string) obj {
		return obj{"plugin_id": id, "latest_version": "1.0.0", "latest_package_identifier": id + ":1.0.0@" + strings.Repeat("d", 64), "label": obj{}, "brief": obj{}, "install_count": 1, "category": "tool"}
	}
	market := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body obj
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || r.Header.Get("X-Api-Key") != "" {
			t.Error("unexpected request")
		}
		hit := makeHit(candidate)
		page := []obj{hit, makeHit(installed)}
		switch r.URL.Path {
		case "/api/v1/plugins/search/advanced":
			if state.Load() == 1 {
				w.WriteHeader(503)
				return
			}
			if body["query"] != "翻译" || body["category"] != "tool" || body["page_size"] != float64(5) {
				t.Error(body)
			}
		case "/api/v1/plugins/batch":
			ids, _ := body["plugin_ids"].([]any)
			if len(ids) != 1 || ids[0] != candidate {
				t.Error(body)
			}
			if state.Load() == 2 {
				w.WriteHeader(500)
				return
			}
			if state.Load() == 3 {
				hit["latest_package_identifier"] = candidate + ":1.0.1@" + strings.Repeat("e", 64)
			}
			decl := obj{"identity": obj{"name": "translate"}, "tools": []obj{{"identity": obj{"name": "run"}, "output_schema": obj{"properties": obj{"result": obj{"type": "number"}}}, "parameters": []obj{
				{"name": "q", "type": "string", "form": "llm", "label": "not returned"},
				{"name": "token", "type": "secret-input", "form": "form", "default": "hidden"},
				{"name": "list", "type": "string", "form": "form", "default": []string{"hidden"}},
			}}}}
			hit["tool"] = decl
			page[1]["tool"] = decl
			if state.Load() == 4 {
				delete(decl, "identity")
			}
		default:
			t.Error(r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(obj{"data": obj{"plugins": page, "total": 2}})
	}))
	defer market.Close()
	daemon := mock.New(t, func(w http.ResponseWriter, _ *http.Request, call mock.Call) {
		if call.Path != "management/installation/ids" || call.Query.Get("category") != "tool" || call.Tenant == "" {
			t.Error(call.Path, call.Query)
		}
		mock.Reply(w, obj{"plugin_ids": []string{installed}})
	})
	var service *usecase.Service
	c := serveConfigured(t, daemon, func(s *usecase.Service) {
		s.Auth.Config.Marketplace = true
		s.Packages = adapter.Packages{HTTP: market.Client(), MarketplaceURL: market.URL}
		service = s
	})
	c.Login()
	discover := func() ([]domain.ToolPackage, error) {
		return service.DiscoverToolPackages(t.Context(), c.Tenant, "翻译")
	}
	got, err := discover()
	if err != nil || len(got) != 1 || got[0].Provider != candidate+"/translate" || len(got[0].Tools) != 1 {
		t.Fatal(got, err)
	}
	tool := got[0].Tools[0]
	if len(tool.Parameters) != 2 || tool.Output["properties"] == nil || tool.Name != "run" {
		t.Fatal(tool)
	}
	raw, _ := json.Marshal(got)
	for _, s := range []string{"hidden", "not returned", "output_schema", installed} {
		if strings.Contains(string(raw), s) {
			t.Fatal(string(raw))
		}
	}
	for _, tc := range []struct {
		state int32
		want  error
	}{{1, domain.ErrMarketplace}, {2, domain.ErrProtocol}, {3, nil}, {4, domain.ErrProtocol}} {
		state.Store(tc.state)
		if items, err := discover(); !errors.Is(err, tc.want) || len(items) != 0 {
			t.Fatal(tc.state, items, err)
		}
	}
	count := calls.Load()
	service.Auth.Config.Marketplace = false
	if _, err := discover(); !errors.Is(err, domain.ErrInvalid) || calls.Load() != count {
		t.Fatal("disabled marketplace contacted")
	}
}
