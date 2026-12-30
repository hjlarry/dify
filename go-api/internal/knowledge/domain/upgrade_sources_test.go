package domain

import (
	"fmt"
	"strings"
	"testing"
)

func TestUpgradeSourceGroups(t *testing.T) {
	docs := []UpgradeDocument{}
	for i := 0; i < 401; i++ {
		docs = append(docs, UpgradeDocument{Kind: "website_crawl", Name: fmt.Sprint(i), Info: Object{"provider": " Web ", "job_id": "batch", "url": "https://example.org/" + fmt.Sprint(i)}})
	}
	for _, cred := range []string{"a", "b", "a"} {
		docs = append(docs, UpgradeDocument{Name: "文档", Kind: "notion_import", Info: Object{"notion_page_id": "页", "workspace_id": "空间", "credential_id": cred}})
	}
	sources, err := GroupUpgradeSources(strings.Repeat("文", 215), docs)
	if err != nil || len(sources) != 5 {
		t.Fatal(err, len(sources))
	}
	for i, n := range []int{200, 200, 1, 2, 1} {
		source := sources[i]
		items := source.Payload["selection"].([]any)
		if len(items) != n || len([]rune(Text(source.Payload["name"]))) != 200 {
			t.Fatal(i, len(items))
		}
		if i < 3 && (docs[i*200].Source != source.Key || source.Payload["root_url"] != docs[i*200].Info["url"]) {
			t.Fatal(i, source.Key)
		}
	}
	if docs[199].Source != "website:web:batch:1" || docs[200].Source != "website:web:batch:2" || docs[401].Source != docs[403].Source || docs[401].Source == docs[402].Source {
		t.Fatal("source grouping")
	}
	if item := sources[3].Payload["selection"].([]any)[0].(Object); item["provider_item_id"] != `["\u7a7a\u95f4","\u9875"]` {
		t.Fatal(item)
	}
	for _, bad := range []string{"notion_import", "website_crawl", "unsupported"} {
		if _, err := GroupUpgradeSources("sample", []UpgradeDocument{{Kind: bad}}); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestUpgradeProfile(t *testing.T) {
	m := UpgradeModels{UpgradeIntent{"langgenius/demo", "demo", "vector"}, UpgradeIntent{"langgenius/demo", "demo", "ranking"}, UpgradeIntent{"langgenius/demo", "demo", "chat"}}
	for _, tc := range []struct {
		raw  any
		want int
	}{{nil, 4}, {0, 4}, {"0", 1}, {-3, 1}, {1234, 100}, {2.8, 2}, {" 5 ", 5}} {
		config, err := m.Configuration(Object{"top_k": tc.raw, "score_threshold_enabled": true, "score_threshold": "0.2"})
		if err != nil || !m.Matches(config) || config["retrieval"].(Object)["topK"] != tc.want {
			t.Fatal(tc, err, config)
		}
		other := m
		other.Rerank.Model = "different"
		if other.Matches(config) {
			t.Fatal("wrong reranker")
		}
	}
	for _, bad := range []Object{{"top_k": "5.0"}, {"score_threshold_enabled": true}, {"score_threshold_enabled": true, "score_threshold": 2}} {
		if _, err := m.Configuration(bad); err == nil {
			t.Fatal(bad)
		}
	}
}
