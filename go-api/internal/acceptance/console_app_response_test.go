package acceptance_test

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestConsoleAppResponse(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	checkEmpty := func(item object) {
		t.Helper()
		if v, ok := item["icon_url"]; !ok || v != nil {
			t.Fatalf("expected explicit null icon_url, got %v (present %v)", v, ok)
		}
	}
	var id string
	for _, route := range []string{"apps", "agent"} {
		body := object{"name": "Console example", "icon_type": "emoji", "icon": "🧰", "icon_background": "#FFEAD5"}
		if route == "apps" {
			body["mode"] = "chat"
		}
		doc := d.JSON("POST", route, body, 201)
		checkEmpty(doc)
		checkEmpty(doc["site"].(object))
		if route == "apps" {
			id = doc["id"].(string)
		}
		list := d.JSON("GET", route, nil, 200)["data"].([]any)
		if len(list) == 0 {
			t.Fatal("missing " + route)
		}
		checkEmpty(list[0].(object))
	}
	var icon bytes.Buffer
	if err := png.Encode(&icon, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	file := d.consoleArchive("files/upload", "icon.png", icon.Bytes(), 201)["id"].(string)
	setIcon := func(file string) {
		pgtest.Exec(t, db, "UPDATE apps SET icon_type='image',icon=$1 WHERE id=$2", file, id)
		pgtest.Exec(t, db, "UPDATE sites SET icon_type='image',icon=$1 WHERE app_id=$2", file, id)
	}
	setIcon(file)
	doc := d.JSON("GET", "apps/"+id, nil, 200)
	for _, item := range []object{doc, doc["site"].(object)} {
		signed, _ := item["icon_url"].(string)
		if !strings.Contains(signed, "/files/"+file+"/file-preview?") {
			t.Fatal("missing signed icon")
		}
		if data := d.Do("GET", strings.TrimPrefix(signed, d.URL), "", nil, 200); !bytes.Equal(data, icon.Bytes()) {
			t.Fatal("unexpected icon bytes")
		}
	}
	setIcon(d.legacyUpload(uuid.NewString(), "other/icon.png"))
	doc = d.JSON("GET", "apps/"+id, nil, 200)
	checkEmpty(doc)
	checkEmpty(doc["site"].(object))
}
