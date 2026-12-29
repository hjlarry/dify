package usecase

import (
	"context"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (f Files) ToolBytes(ctx context.Context, u domain.Upload) ([]byte, error) {
	scoped := u.AgentRun != "" && u.ID != "" && strings.HasPrefix(u.Key, "agent-call/"+u.Tenant+"/"+u.ID+"/")
	if u.Tenant == "" || (!scoped && !strings.HasPrefix(u.Key, "tools/"+u.Tenant+"/")) || path.Clean(u.Key) != u.Key {
		return nil, domain.ErrFile
	}
	limit := u.Size
	if limit < 0 {
		limit = int64(max(f.Limits.File, f.Limits.Video, f.Limits.Audio, f.Limits.Image)) << 20
	}
	data, err := f.Objects.Read(ctx, u.Key, limit)
	if err != nil || u.Size >= 0 && int64(len(data)) != u.Size {
		return nil, domain.ErrFile
	}
	return data, nil
}

func (f Files) SignedTool(ctx context.Context, name, stamp, nonce, signature string) (domain.Upload, []byte, error) {
	id, extension, ok := strings.Cut(name, ".")
	if !ok || extension == "" || !f.Preview.Verify("file", id, stamp, nonce, signature, time.Now()) {
		return domain.Upload{}, nil, domain.ErrToolSignature
	}
	tenant, err := f.Store.SignedToolTenant(ctx, id)
	if err != nil {
		return domain.Upload{}, nil, err
	}
	u, err := f.Store.ToolFile(ctx, tenant, id)
	if err != nil {
		return domain.Upload{}, nil, err
	}
	if u.AgentRun != "" {
		return domain.Upload{}, nil, domain.ErrFile
	}
	u.Extension = extension
	data, err := f.ToolBytes(ctx, u)
	return u, data, err
}

const linkID = `[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}`

var fileLink = regexp.MustCompile(`/files/(?:(` + linkID + `)/(image|file)-preview|tools/(` + linkID + `)\.([A-Za-z0-9]+))(?:\?[^\s)"'<>]*)?`)

func (f Files) SignContent(ctx context.Context, tenant string, segments []domain.Object) error {
	var uploads, tools []string
	for _, s := range segments {
		for _, part := range fileLink.FindAllStringSubmatch(domain.Text(s["content"]), -1) {
			if part[1] != "" {
				uploads = append(uploads, strings.ToLower(part[1]))
			} else {
				tools = append(tools, strings.ToLower(part[3]))
			}
		}
	}
	granted := map[string]bool{}
	if len(uploads)+len(tools) > 0 {
		up, tool, err := f.Store.ContentGrants(ctx, tenant, uploads, tools)
		if err != nil {
			return err
		}
		for _, id := range up {
			granted["u"+id] = true
		}
		for _, id := range tool {
			granted["t"+id] = true
		}
	}
	now := time.Now()
	for _, s := range segments {
		s["sign_content"] = f.signLinks(domain.Text(s["content"]), granted, now)
		attachments, _ := s["attachments"].([]domain.Object)
		for _, file := range attachments {
			u, err := f.URL(domain.Text(file["id"]), "image", false)
			if err != nil {
				return err
			}
			file["source_url"] = u
		}
	}
	return nil
}

func (f Files) signLinks(content string, granted map[string]bool, now time.Time) string {
	return fileLink.ReplaceAllStringFunc(content, func(link string) string {
		part := fileLink.FindStringSubmatch(link)
		up, tool := strings.ToLower(part[1]), strings.ToLower(part[3])
		var uri string
		if granted["u"+up] {
			uri, _ = f.Preview.URI(part[2], up, false, now)
		} else if granted["t"+tool] {
			uri, _ = f.Preview.ToolURI(tool, part[4], now)
		}
		if uri != "" {
			return uri
		}
		plain, _, _ := strings.Cut(link, "?")
		return plain
	})
}
