package repo

import (
	"context"
	"errors"
	"math"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

type Upload struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Mime string `json:"mime_type"`
	Size int32  `json:"size"`
	Hash string `json:"hash"`
	key  string
}

var (
	extension      = regexp.MustCompile("^[.][a-zA-Z0-9][a-zA-Z0-9_+.-]{0,31}$")
	missingPayload = &domain.Failure{Status: 404, Code: "skill_file_payload_missing", Message: "skill file payload is missing"}
	missingArchive = &domain.Failure{Status: 404, Code: "skill_archive_missing", Message: "skill archive is missing"}
)

func (s *Store) stage(ctx context.Context, sc domain.Scope, name, typ string, data []byte) (Upload, error) {
	if len(data) > math.MaxInt32 || utf8.RuneCountInString(name) > 255 || utf8.RuneCountInString(typ) > 255 {
		return Upload{}, domain.Fail("invalid_skill_file", "invalid skill file")
	}
	if typ == "" {
		typ = domain.GuessMime(name)
	}
	ext := path.Ext(name)
	if !extension.MatchString(ext) {
		switch typ {
		case "application/zip":
			ext = ".zip"
		case "application/json":
			ext = ".json"
		case "text/markdown":
			ext = ".md"
		case "text/plain":
			ext = ".txt"
		default:
			ext = ".bin"
		}
		if !strings.Contains(name, ".") {
			name += ext
		}
	}
	key := "tools/" + sc.Tenant + "/" + strings.ReplaceAll(uuid.NewString(), "-", "") + ext
	if err := blob.SaveGenerated(ctx, s.Objects, key, data); err != nil {
		return Upload{}, err
	}
	return Upload{ID: uuid.NewString(), Name: name, Mime: typ, Size: int32(len(data)), Hash: domain.Digest(data), key: key}, nil
}

func (u Upload) insert(ctx context.Context, q *sqlc.Queries, sc domain.Scope) error {
	return q.StoreSkillBlob(ctx, sqlc.StoreSkillBlobParams{Tenant: sc.Tenant, Account: sc.Account, FileID: u.ID, Name: u.Name, Mimetype: u.Mime, StorageKey: u.key, Size: u.Size})
}

// When COMMIT is ambiguous, only remove a staged object after confirming
// that no persisted row references its id.
func (s *Store) discard(ctx context.Context, tenant string, pending []Upload) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	for _, item := range pending {
		_, err := sqlc.New(s.Pool).SkillBlob(cleanup, sqlc.SkillBlobParams{Tenant: tenant, FileID: item.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			_ = s.Objects.Remove(cleanup, item.key)
		}
	}
}

func (s *Store) Upload(ctx context.Context, sc domain.Scope, name, typ string, data []byte) (Upload, error) {
	u, err := s.stage(ctx, sc, name, typ, data)
	if err != nil {
		return Upload{}, err
	}
	if err = u.insert(ctx, sqlc.New(s.Pool), sc); err != nil {
		s.discard(ctx, sc.Tenant, []Upload{u})
		return Upload{}, err
	}
	return u, nil
}

func (s *Store) content(ctx context.Context, tenant, id string, archive bool) ([]byte, error) {
	missing, limit := missingPayload, s.Limits.Bytes
	if archive {
		missing = missingArchive
		limit = max(limit, s.Limits.Archive)
	}
	if uuid.Validate(id) != nil {
		return nil, missing
	}
	row, err := sqlc.New(s.Pool).SkillBlob(ctx, sqlc.SkillBlobParams{Tenant: tenant, FileID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missing
	}
	if err != nil {
		return nil, err
	}
	if int64(row.Size) > limit {
		return nil, s.Limits.TooLarge()
	}
	data, err := s.Objects.Read(ctx, row.FileKey, limit)
	if errors.Is(err, blob.ErrSize) {
		return nil, s.Limits.TooLarge()
	}
	if err != nil {
		return nil, missing
	}
	return data, nil
}

func checkTools(ctx context.Context, q *sqlc.Queries, tenant string, files []domain.File) error {
	var ids []string
	for _, f := range files {
		if f.Tool != nil {
			id, err := uuid.Parse(*f.Tool)
			if err != nil {
				return missingPayload
			}
			ids = append(ids, id.String())
		}
	}
	if len(ids) == 0 {
		return nil
	}
	sizes, err := q.SkillToolSizes(ctx, sqlc.SkillToolSizesParams{Tenant: tenant, Ids: ids})
	if err != nil {
		return err
	}
	byID := make(map[string]int64, len(sizes))
	for _, row := range sizes {
		byID[row.ID] = int64(row.Size)
	}
	for i := range files {
		f := &files[i]
		if f.Tool == nil {
			continue
		}
		key := uuid.MustParse(*f.Tool).String()
		size, ok := byID[key]
		if !ok {
			return missingPayload
		}
		f.Tool = &key
		f.Size = &size
	}
	return nil
}

func (s *Store) Attachment(ctx context.Context, sc domain.Scope, id string) ([]byte, error) {
	b, err := s.content(ctx, sc.Tenant, id, false)
	if errors.Is(err, missingPayload) {
		return nil, &domain.Failure{Status: 404, Code: "skill_assistant_attachment_missing", Message: "Skill Builder attachment is missing"}
	}
	return b, err
}

func (s *Store) StageAgentArchive(ctx context.Context, scope domain.Scope, filename, name string, data []byte) (domain.StagedArchive, error) {
	p, err := s.Limits.AgentArchive(data, filename, name)
	if err != nil {
		return domain.StagedArchive{}, err
	}
	u, err := s.stage(ctx, scope, p.Name+".zip", "application/zip", p.Data)
	if err != nil {
		return domain.StagedArchive{}, err
	}
	return domain.StagedArchive{ID: u.ID, Key: u.key, Name: p.Name, Description: p.Description, Hash: u.Hash, Size: u.Size}, nil
}

func (s *Store) DiscardAgentArchives(ctx context.Context, tenant string, archives []domain.StagedArchive) {
	uploads := make([]Upload, 0, len(archives))
	for _, archive := range archives {
		if archive.Key != "" {
			uploads = append(uploads, Upload{ID: archive.ID, key: archive.Key})
		}
	}
	s.discard(ctx, tenant, uploads)
}
