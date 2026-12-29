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
				fmt.Fprint(w, `{"groups":[],"members":[{"id":"m"}]}`)
			case 2:
				fmt.Fprint(w, `{"groups":[],"members":[]}`)
			default:
				fmt.Fprint(w, `{"groups":[{"id":"g","name":"Design","groupSize":6}],"members":[{"id":"m","name":"Owner","email":"owner@example.org","avatar":"","other":1}]}`)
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
			fmt.Fprint(w, `{"message":"success"}`)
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
