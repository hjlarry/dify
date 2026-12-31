package httpclient_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestWebAppSubjects(t *testing.T) {
	var mode, writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Enterprise-Api-Secret-Key") != "local" || r.Header.Get("Authorization") != "" {
			t.Error("wrong authorization")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /inner/api/webapp/subjects":
			if r.URL.Query().Get("appId") != "app" {
				t.Error("app scope")
			}
			switch mode.Load() {
			case 0:
				w.WriteHeader(404)
			case 1:
				_, _ = fmt.Fprint(w, `{"groups":[],"members":[{"id":"m"}]}`)
			case 2:
				_, _ = fmt.Fprint(w, `{"groups":[],"members":[]}`)
			default:
				_, _ = fmt.Fprint(w, `{"groups":[{"id":"g","name":"Design","groupSize":6}],"members":[{"id":"m","name":"Owner","email":"owner@example.org","avatar":"","other":1}]}`)
			}
		case "POST /inner/api/webapp/access-mode":
			var body struct {
				AppID, AccessMode string
				Subjects          []map[string]string
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.AppID != "app" {
				t.Error("body")
			}
			if body.AccessMode == "private" {
				if !reflect.DeepEqual(body.Subjects, []map[string]string{{"subjectType": "group", "subjectId": "g"}, {"subjectType": "account", "subjectId": "m"}}) {
					t.Error(body)
				}
			} else if body.AccessMode != "sso_verified" || body.Subjects != nil {
				t.Error(body)
			}
			writes.Add(1)
			_, _ = fmt.Fprint(w, `{"message":"success"}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	_, e, err := httpclient.New(config.Config{Edition: "ENTERPRISE", EnterpriseAPIURL: srv.URL, EnterpriseAPISecret: "local"})
	if err != nil {
		t.Fatal(err)
	}
	a := commercial.WebAccess{Mode: "private", Groups: []string{"g"}, Members: []string{"m"}}
	for i := int32(0); i <= 3; i++ {
		mode.Store(i)
		err := e.SetWebAppAccess(t.Context(), "app", a)
		if (err == nil) != (i == 3) || writes.Load() != max(i-1, 0) {
			t.Fatal(i, writes.Load(), err)
		}
	}
	if err := e.SetWebAppAccess(t.Context(), "app", commercial.WebAccess{Mode: "sso_verified"}); err != nil {
		t.Fatal(err)
	}
	if err := e.SetWebAppAccess(t.Context(), "app", commercial.WebAccess{Mode: "unknown"}); err == nil || writes.Load() != 3 {
		t.Fatal("unexpected write")
	}
}

func TestInitialWebAppAccess(t *testing.T) {
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if r.Method != "POST" || r.URL.Path != "/inner/api/webapp/access-mode" || r.Header.Get("Enterprise-Api-Secret-Key") != "local" ||
			json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || body["appId"] != "new" || body["accessMode"] != "private" {
			t.Error("unexpected initial access request", r.Method, r.URL.Path, body)
			w.WriteHeader(400)
			return
		}
		if writes.Add(1) > 1 {
			w.WriteHeader(503)
			return
		}
		_, _ = fmt.Fprint(w, `{"message":"ok"}`)
	}))
	defer srv.Close()
	_, e, err := httpclient.New(config.Config{Edition: "ENTERPRISE", EnterpriseAPIURL: srv.URL, EnterpriseAPISecret: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.InitializeWebAppAccess(t.Context(), "new", "private"); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][2]string{{"", "public"}, {"new", "unknown"}, {"new", "private"}} {
		if err = e.InitializeWebAppAccess(t.Context(), invalid[0], invalid[1]); err == nil {
			t.Fatal(invalid)
		}
	}
	if writes.Load() != 2 {
		t.Fatal(writes.Load())
	}
}

func TestCleanupWebApp(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" || r.URL.RequestURI() != "/inner/api/webapp/clean?appId=app" || r.Header.Get("Enterprise-Api-Secret-Key") != "local" {
			t.Error("bad cleanup scope")
		}
		if calls.Add(1) == 1 {
			_, _ = fmt.Fprint(w, "{}")
			return
		}
		w.WriteHeader(503)
	}))
	defer srv.Close()
	_, p, err := httpclient.New(config.Config{Edition: "ENTERPRISE", EnterpriseAPIURL: srv.URL, EnterpriseAPISecret: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.CleanupWebApp(t.Context(), ""); err == nil {
		t.Fatal("unscoped cleanup")
	}
	if err := p.CleanupWebApp(t.Context(), "app"); err != nil {
		t.Fatal(err)
	}
	if err := p.CleanupWebApp(t.Context(), "app"); err == nil || calls.Load() != 2 {
		t.Fatal(err)
	}
}
