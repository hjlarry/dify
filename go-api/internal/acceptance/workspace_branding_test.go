package acceptance_test

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestWorkspaceLogoJourney(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "CAN_REPLACE_LOGO=true")
	d.start("api")
	d.Login()
	const config = "workspaces/custom-config"
	const upload = config + "/webapp-logo/upload"
	raw := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="14"><rect width="12" height="14"/></svg>`)
	d.consoleArchive(upload, "logo.jpeg", raw, 415)
	up := d.consoleArchive(upload, "company.SVG", raw, 201)
	if len(up) != 1 || up["id"] == nil {
		t.Fatal(up)
	}
	data := d.JSON("POST", config, object{"replace_webapp_logo": up["id"], "remove_webapp_brand": true}, 200)
	tenant := data["tenant"].(object)
	url := d.URL + "/files/workspaces/" + tenant["id"].(string) + "/webapp-logo"
	if got := d.JSON("GET", config, nil, 200); got["replace_webapp_logo"] != url || got["remove_webapp_brand"] != true {
		t.Fatal(got)
	}
	req, err := http.NewRequestWithContext(t.Context(), "GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || !bytes.Equal(raw, b) || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("response %d %v (%v)", resp.StatusCode, resp.Header, err)
	}
	d.JSON("POST", config, object{"replace_webapp_logo": ""}, 200)
	d.Do("GET", strings.TrimPrefix(url, d.URL), "", nil, 404)
}
