package adapter

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (c *SpaceClient) ReadFiles(ctx context.Context, g domain.SpaceGrant, f domain.SpaceFileQuery) (domain.Object, error) {
	if _, err := g.Policy(); err != nil || !g.OpenFiles || !g.ValidFor(g.SpaceAccess) || uuid.Validate(g.Space) != nil || domain.FileOperation(f.Command) != g.Operation {
		return nil, domain.ErrSpaceDenied
	}
	q := url.Values{}
	add := func(key, value string) {
		if value != "" {
			q.Set(key, value)
		}
	}
	add("consistencyClass", f.Consistency)
	size := int64(1 << 20)
	switch f.Command {
	case "diff":
		q.Set("oldPath", f.OldPath)
		q.Set("newPath", f.NewPath)
		q.Set("semantic", strconv.FormatBool(f.Semantic))
		add("mode", f.Mode)
	case "stat":
		q.Set("path", f.Path)
		size = 256 << 10
	default:
		q.Set("path", f.Path)
		q.Set("limit", strconv.Itoa(f.Limit))
		add("cursor", f.Cursor)
		switch f.Command {
		case "tree":
			if f.Depth > 0 {
				q.Set("depth", strconv.Itoa(f.Depth))
			}
		case "grep":
			q.Set("q", f.Text)
			if f.TimeoutMS > 0 {
				q.Set("timeoutMs", strconv.Itoa(f.TimeoutMS))
			}
		case "find":
			add("metadataKey", f.MetadataKey)
			add("metadataValue", f.MetadataValue)
			add("nameContains", f.NameContains)
			add("resourceType", f.ResourceType)
		}
	}
	query := q.Encode()
	if len(query) > 16<<10 {
		return nil, domain.SpaceRejection(413)
	}
	path := "/knowledge-spaces/" + url.PathEscape(g.Space) + "/fs/" + f.Command + "?" + query
	return c.knowledgeJSON(ctx, g, http.MethodGet, path, nil, size, domain.ProductRejection)
}
