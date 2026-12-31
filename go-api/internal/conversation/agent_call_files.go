package conversation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func callImageMatches(media string, b []byte) bool {
	kind, _, _ := strings.Cut(media, ";")
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "image/png":
		return bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"))
	case "image/jpeg", "image/jpg":
		return bytes.HasPrefix(b, []byte("\xff\xd8\xff"))
	case "image/gif":
		return bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a"))
	case "image/webp":
		return len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP"
	}
	return true
}

func (s *Service) UploadCallFile(ctx context.Context, ticket, name, media string, stream io.Reader) (object, error) {
	c, o, err := s.openTicket(ctx, "upload", ticket)
	if err != nil {
		return nil, err
	}
	if c.Name != name || c.Media != media {
		return nil, domain.ErrFileAccess
	}
	limit := min(c.Max, s.PluginUploadLimit())
	data, err := io.ReadAll(io.LimitReader(stream, limit+1))
	if err != nil {
		return nil, domain.ErrInvalid
	}
	if int64(len(data)) > limit {
		return nil, run.ErrMaterialSize
	}
	files := s.Workflows.Knowledge.Files
	f, err := files.Limits.Prepare(knowledge.FileInput{Name: name, Media: media, Data: data}, false)
	var reject *identity.Rejection
	if errors.As(err, &reject) && reject.Status == 413 {
		return nil, run.ErrMaterialSize
	}
	if err != nil || !callImageMatches(media, data) {
		return nil, run.ErrMaterialType
	}
	f.Name, f.ID, f.Tenant, f.Actor = name, c.ID, o.Parent.Tenant, o.Parent.User
	f.Key = fmt.Sprintf("agent-call/%s/%s/%x/%s", f.Tenant, f.ID, sha256.Sum256(data), strings.ReplaceAll(uuid.NewString(), "-", ""))
	if err = s.storeCallUpload(ctx, o, f, data); err != nil {
		return nil, err
	}
	return object{"id": f.ID, "reference": engine.FileReference(f.ID), "name": name, "mime_type": media, "size": f.Size, "source_url": nil}, nil
}

// Stage concurrent attempts separately. Keep an ambiguous commit until
// PostgreSQL confirms which object the durable receipt references.
func (s *Service) storeCallUpload(ctx context.Context, o run.CallFileOwner, f knowledge.Upload, data []byte) error {
	files := s.Workflows.Knowledge.Files
	if err := blob.SaveGenerated(ctx, files.Objects, f.Key, data); err != nil {
		return domain.ErrFileAccess
	}
	if err := s.Workflows.Runs.SaveCallFile(ctx, o, f); err == nil {
		return nil
	}
	clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	existing, err := files.Store.ToolFile(clean, f.Tenant, f.ID)
	if errors.Is(err, knowledge.ErrFile) || err == nil && existing.Key != f.Key {
		_ = files.Objects.Remove(clean, f.Key)
	}
	if err != nil || existing.AgentRun != o.Native || existing.Name != f.Name || existing.Media != f.Media || existing.Size != f.Size || path.Dir(existing.Key) != path.Dir(f.Key) {
		return domain.ErrFileAccess
	}
	return s.Workflows.CheckCallObject(clean, existing.Key)
}

func (s *Service) DownloadCallFile(ctx context.Context, ticket string) (string, []byte, error) {
	if reply, ok := strings.CutPrefix(ticket, "reply."); ok {
		return s.downloadReply(ctx, reply)
	}
	c, o, err := s.openTicket(ctx, "download", ticket)
	if err != nil {
		return "", nil, err
	}
	method := "tool_file"
	if c.Local {
		method = "local_file"
	}
	f, err := s.Workflows.CallContent(ctx, o, method, c.ID)
	if err != nil {
		return "", nil, err
	}
	files := s.Workflows.Knowledge.Files
	var data []byte
	if c.Local {
		data, err = files.Bytes(ctx, f)
	} else {
		data, err = files.ToolBytes(ctx, f)
	}
	if err != nil {
		return "", nil, run.CallError("file_deleted")
	}
	return f.Name, data, nil
}
