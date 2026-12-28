package domain

import (
	"cmp"
	"github.com/google/uuid"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"strings"
)

var ErrNotionCredential = identity.Reject(404, "not_found", "Credential not found.")

type NotionWorkspace struct {
	Credential string       `json:"credential_id"`
	ID         string       `json:"workspace_id"`
	Pages      []NotionPage `json:"pages"`
}
type NotionPage struct {
	ID   string `json:"page_id"`
	Name string `json:"page_name"`
	Icon Object `json:"page_icon"`
	Type string `json:"type"`
}

func NotionIcon(icon Object) Object {
	if icon == nil {
		return nil
	}
	value := Object{"type": nil, "url": nil, "emoji": nil}
	for field := range value {
		if s, ok := icon[field].(string); ok {
			value[field] = s
		}
	}
	return value
}
func NotionSources(workspaces []NotionWorkspace) ([]DocumentSource, error) {
	pages := []DocumentSource{}
	seen := map[string]bool{}
	for _, w := range workspaces {
		if uuid.Validate(w.Credential) != nil || w.ID == "" || strings.ContainsRune(w.ID, 0) {
			return nil, ErrNotionCredential
		}
		for _, p := range w.Pages {
			if uuid.Validate(p.ID) != nil || p.Type != "page" && p.Type != "database" || seen[p.ID] || strings.ContainsRune(p.Name, 0) {
				return nil, Invalid("Invalid Notion page.")
			}
			seen[p.ID] = true
			name := []rune(cmp.Or(p.Name, "nopagename"))
			pages = append(pages, DocumentSource{Type: "notion_import", Name: string(name[:min(255, len(name))]), Info: Object{"credential_id": w.Credential, "notion_workspace_id": w.ID, "notion_page_id": p.ID, "notion_page_icon": NotionIcon(p.Icon), "type": p.Type}})
		}
	}
	if len(pages) == 0 {
		return nil, Invalid("No notion info list found.")
	}
	return pages, nil
}

type NotionBinding struct {
	ID        string
	Token     string `json:"-"`
	Workspace Object
	Created   int64
}

type NotionGrant struct {
	Client, Redirect, Code, Tenant string
	Secret                         string `json:"-"`
	Internal                       string `json:"-"`
}

var ErrBindingMissing = identity.Reject(404, "not_found", "Data source binding not found.")
