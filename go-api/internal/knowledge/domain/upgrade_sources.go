package domain

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

func UpgradeConflict(reason string) error { return identity.Reject(409, "conflict", reason) }

type UpgradeDocument struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Info     Object `json:"info"`
	Metadata Object `json:"metadata"`
	Indexing string `json:"indexing"`
	Display  string `json:"display"`
	Enabled  bool   `json:"enabled"`
	Archived bool   `json:"archived"`
	Upload   string `json:"upload"`
	Source   string `json:"source"`
}

type UpgradeSource struct {
	Key     string `json:"key"`
	Payload Object `json:"payload"`
}

func notionWorkspace(info Object) string {
	if id := Text(info["notion_workspace_id"]); id != "" {
		return id
	}
	return Text(info["workspace_id"])
}

// Documents arrive in legacy position/id order. Preserve that order when
// partitioning each provider selection into bounded import batches.
func GroupUpgradeSources(name string, documents []UpgradeDocument) ([]UpgradeSource, error) {
	var keys []string
	groups := map[string][]*UpgradeDocument{}
	for i := range documents {
		doc := &documents[i]
		var key string
		switch doc.Kind {
		case "upload_file":
			doc.Upload = Text(doc.Info["upload_file_id"])
			if doc.Upload != "" && uuid.Validate(doc.Upload) != nil {
				return nil, UpgradeConflict("Invalid upload file identity")
			}
			continue
		case "notion_import":
			workspace := notionWorkspace(doc.Info)
			if workspace == "" {
				return nil, UpgradeConflict("Notion document has no workspace identity")
			}
			key = "notion:" + workspace + ":" + Text(doc.Info["credential_id"])
		case "website_crawl":
			provider := strings.ToLower(strings.TrimSpace(Text(doc.Info["provider"])))
			if provider == "" || Text(doc.Info["url"]) == "" {
				return nil, UpgradeConflict("Website document has incomplete source identity")
			}
			key = "website:" + provider + ":" + Text(doc.Info["job_id"])
		default:
			return nil, UpgradeConflict("Unsupported legacy document source type: " + doc.Kind)
		}
		if _, found := groups[key]; !found {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], doc)
	}
	sources := []UpgradeSource{}
	for _, key := range keys {
		group := groups[key]
		for offset := 0; offset < len(group); offset += 200 {
			id := fmt.Sprintf("%s:%d", key, offset/200+1)
			if utf8.RuneCountInString(id) > 255 {
				return nil, UpgradeConflict("Invalid source identity")
			}
			batch := group[offset:min(offset+200, len(group))]
			payload, err := upgradeSourcePayload(name, batch)
			if err != nil {
				return nil, err
			}
			sources = append(sources, UpgradeSource{Key: id, Payload: payload})
			for _, doc := range batch {
				doc.Source = id
			}
		}
	}
	return sources, nil
}

func upgradeSourcePayload(dataset string, batch []*UpgradeDocument) (Object, error) {
	name := func(suffix string) string { r := []rune(dataset + suffix); return string(r[:min(200, len(r))]) }
	first := batch[0].Info
	selection := make([]any, len(batch))
	if batch[0].Kind == "notion_import" {
		workspace := notionWorkspace(first)
		for i, doc := range batch {
			page := Text(doc.Info["notion_page_id"])
			item, err := pyjson.CompactASCII([]string{workspace, page})
			if err != nil {
				return nil, err
			}
			kind := Text(doc.Info["type"])
			if kind == "" {
				kind = "page"
			}
			selection[i] = Object{"name": doc.Name, "page_id": page, "provider_item_id": item, "type": kind, "workspace_id": workspace}
		}
		return Object{"kind": "online_document", "name": name(" Notion"), "plugin_id": "langgenius/notion_datasource", "provider": "notion_datasource",
			"datasource": "notion_datasource", "parameters": Object{}, "sync_policy": "manual", "legacy_credential_id": Text(first["credential_id"]),
			"legacy_workspace_id": workspace, "selection": selection}, nil
	}
	for i, doc := range batch {
		selection[i] = Object{"source_url": Text(doc.Info["url"]), "title": doc.Name}
	}
	only := true
	if v, ok := first["only_main_content"]; ok {
		only = upgradeTruthy(v)
	}
	return Object{"kind": "website_crawl", "name": name(" Web"), "provider": Text(first["provider"]), "datasource": "crawl",
		"parameters": Object{"only_main_content": only}, "root_url": Text(first["url"]), "crawl_options": Object{"include_subpages": false, "limit": len(batch)},
		"selection": selection, "sync_policy": "manual"}, nil
}
