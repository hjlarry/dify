package transport_test

import (
	"encoding/json"
	"testing"
)

func TestExploreBanners(t *testing.T) {
	f := fixture(t)
	const path = "/console/api/explore/banners"
	read := func(query string) []map[string]any {
		t.Helper()
		r := f.expect("GET", path+query, "", nil, 200)
		var v []map[string]any
		if err := json.Unmarshal(r.Body.Bytes(), &v); err != nil || v == nil {
			t.Fatal(r.Body.String())
		}
		return v
	}
	cfg := &f.auth.Config
	cfg.ExploreBanner = true
	if _, err := f.db.Exec(t.Context(), `INSERT INTO exporle_banners(id,content,link,sort,status,created_at,language)
 SELECT gen_random_uuid(),json_build_object('title',title,'category','','description','','img-src','logo','secret',true),'link',rank,status,'2024-01-03T12:11:00.123400',language
 FROM (VALUES ('english',5,'enabled','en-US'),('hidden',1,'disabled','ja-JP'),('unknown',3,'enabled','hi-IN'),('later',8,'enabled','fr-FR'),('first',2,'enabled','fr-FR')) b(title,rank,status,language)`); err != nil {
		t.Fatal(err)
	}
	if len(read("")) != 0 {
		t.Fatal("community returned banners")
	}
	cfg.Edition = "CLOUD"
	cfg.ExploreBanner = false
	if len(read("")) != 0 {
		t.Fatal("disabled banners")
	}
	cfg.ExploreBanner = true
	for _, query := range []string{"", "?language=hi-IN", "?language=ja-JP", "?language=zh-Hans"} {
		got := read(query)
		if len(got) != 1 || got[0]["content"].(map[string]any)["title"] != "english" {
			t.Fatal(query, got)
		}
	}
	fr := read("?language=fr-FR")
	if len(fr) != 2 || fr[0]["sort"] != float64(2) || fr[1]["sort"] != float64(8) || fr[0]["created_at"] != "2024-01-03T12:11:00.123400" {
		t.Fatal(fr)
	}
	content := fr[0]["content"].(map[string]any)
	if len(content) != 4 || content["img-src"] != "logo" || content["title"] != "first" || content["category"] != "" || content["description"] != "" {
		t.Fatal(content)
	}
}
