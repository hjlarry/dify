package adapter

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// BindNotion supports workspaces using the pre-plugin OAuth integration.
func (n *NotionClient) BindNotion(ctx context.Context, g domain.NotionGrant) (domain.NotionBinding, error) {
	var b domain.NotionBinding
	r := notionReader{client: n.client, budget: 64 << 20, token: g.Internal}
	if g.Internal != "" {
		user, err := r.request(ctx, "users/me", "", false)
		if err != nil {
			return b, err
		}
		name := "workspace"
		if user["object"] == "user" {
			details := domain.Child(user[domain.Text(user["type"])])
			if v, ok := details["workspace_name"].(string); ok {
				name = v
			}
		}
		b.Workspace = domain.Object{"workspace_name": name, "workspace_id": g.Tenant}
	} else {
		data := url.Values{"code": {g.Code}, "grant_type": {"authorization_code"}, "redirect_uri": {g.Redirect}}
		req, err := http.NewRequestWithContext(ctx, "POST", "https://api.notion.com/v1/oauth/token", strings.NewReader(data.Encode()))
		if err != nil {
			return b, badNotion
		}
		req.SetBasicAuth(g.Client, g.Secret)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		grant, err := r.fetch(req)
		if err != nil {
			return b, err
		}
		r.token = domain.Text(grant["access_token"])
		if r.token == "" {
			return b, badNotion
		}
		b.Workspace = grant
	}
	b.Token = r.token
	info, err := r.workspace(ctx, b.Workspace)
	if err != nil {
		return domain.NotionBinding{}, err
	}
	b.Workspace = info
	return b, nil
}

func (n *NotionClient) SyncNotion(ctx context.Context, b domain.NotionBinding) (domain.Object, error) {
	if b.Token == "" {
		return nil, badNotion
	}
	r := notionReader{client: n.client, budget: 64 << 20, token: b.Token}
	return r.workspace(ctx, b.Workspace)
}

func (r *notionReader) workspace(ctx context.Context, old domain.Object) (domain.Object, error) {
	info := domain.Object{}
	for _, key := range []string{"workspace_name", "workspace_id", "workspace_icon"} {
		info[key] = nil
		if v, ok := old[key].(string); ok {
			info[key] = v
		}
	}
	pages := []domain.Object{}
	for _, kind := range []string{"page", "database"} {
		seen := map[string]bool{}
		cursor := ""
		for {
			if seen[cursor] {
				return nil, badNotion
			}
			seen[cursor] = true
			data, err := r.query(ctx, "search", cursor, domain.Object{"filter": domain.Object{"value": kind, "property": "object"}})
			if err != nil {
				return nil, err
			}
			rows, ok := data["results"].([]any)
			if !ok {
				return nil, badNotion
			}
			for _, row := range rows {
				page, err := r.pageSummary(ctx, kind, domain.Child(row))
				if err != nil {
					return nil, err
				}
				pages = append(pages, page)
			}
			if data["has_more"] != true {
				break
			}
			cursor = domain.Text(data["next_cursor"])
			if cursor == "" {
				return nil, badNotion
			}
		}
	}
	info["pages"], info["total"] = pages, len(pages)
	return info, nil
}

func (r *notionReader) pageSummary(ctx context.Context, kind string, row domain.Object) (domain.Object, error) {
	id := domain.Text(row["id"])
	if id == "" {
		return nil, badNotion
	}
	name := "Untitled"
	readTitle := func(raw any) {
		if title, ok := raw.([]any); ok && len(title) > 0 {
			if text, ok := domain.Child(title[0])["plain_text"].(string); ok {
				name = text
			}
		}
	}
	if kind == "database" {
		readTitle(row["title"])
	} else {
		for _, v := range domain.Child(row["properties"]) {
			readTitle(domain.Child(v)["title"])
		}
	}
	var icon domain.Object
	if source := domain.Child(row["icon"]); len(source) > 0 {
		typ := domain.Text(source["type"])
		if typ == "external" || typ == "file" {
			link := domain.Text(domain.Child(source[typ])["url"])
			if link == "" {
				return nil, badNotion
			}
			if !strings.HasPrefix(link, "http") {
				link = "https://www.notion.so" + link
			}
			icon = domain.Object{"type": "url", "url": link}
		} else {
			icon = domain.Object{"type": "emoji", "emoji": domain.Text(source[typ])}
		}
	}
	parent := domain.Child(row["parent"])
	seen := map[string]bool{}
	for parent["type"] == "block_id" {
		block := domain.Text(parent["block_id"])
		if uuid.Validate(block) != nil || seen[block] {
			return nil, badNotion
		}
		seen[block] = true
		v, err := r.request(ctx, "blocks/"+block, "", false)
		if err != nil {
			return nil, err
		}
		parent = domain.Child(v["parent"])
	}
	owner := domain.Text(parent[domain.Text(parent["type"])])
	if parent["type"] == "workspace" {
		owner = "root"
	}
	if owner == "" {
		return nil, badNotion
	}
	return domain.Object{"page_id": id, "page_name": name, "page_icon": icon, "parent_id": owner, "type": kind}, nil
}
