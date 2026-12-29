package repo

import (
	"bytes"
	"context"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

type Content struct {
	Path    string  `json:"path"`
	Mime    string  `json:"mime_type"`
	Content *string `json:"content"`
	Size    int     `json:"size"`
	Hash    string  `json:"hash"`
	Payload []byte  `json:"-"`
}

func (s *Store) Content(ctx context.Context, sc domain.Scope, id, vid, name string) (Content, error) {
	name, err := domain.Path(name)
	if err != nil {
		return Content{}, err
	}
	var files []domain.File
	var data []byte
	if vid != "" {
		_, _, z, err := s.archived(ctx, sc, id, vid)
		if err != nil {
			return Content{}, err
		}
		p, err := domain.VersionFiles(z, s.Limits, name)
		if err != nil {
			return Content{}, err
		}
		files, data = p.Files, p.Payloads[name]
	} else {
		q := sqlc.New(s.Pool)
		if _, err := info(ctx, q, sc.Tenant, id); err != nil {
			return Content{}, err
		}
		files, err = skillFiles(ctx, q, sc.Tenant, id, name)
		if err != nil {
			return Content{}, err
		}
	}
	if len(files) == 0 || files[0].Kind != "file" {
		return Content{}, &domain.Failure{Status: 404, Code: "skill_file_not_found", Message: "skill file was not found"}
	}
	f := files[0]
	if f.Content != nil {
		data = []byte(*f.Content)
	} else if f.Tool != nil {
		data, err = s.content(ctx, sc.Tenant, *f.Tool, false)
		if err != nil {
			return Content{}, err
		}
		if utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 {
			text := string(data)
			f.Content = &text
		}
	} else if data == nil {
		return Content{}, domain.Fail("invalid_skill_file", "skill file storage is invalid")
	}
	mime := domain.GuessMime(name)
	if f.Mime != nil && *f.Mime != "" {
		mime = *f.Mime
	}
	return Content{Path: name, Mime: mime, Content: f.Content, Size: len(data), Hash: domain.Digest(data), Payload: data}, nil
}
