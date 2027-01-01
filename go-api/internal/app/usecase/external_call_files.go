package usecase

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func (s *Service) externalPartBytes(ctx context.Context, part domain.ExternalPart, media string, remaining int) ([]byte, string, string) {
	limit, _ := s.externalFileLimit(media)
	if limit < 0 {
		return nil, "", "invalid_file_part"
	}
	bound := min(limit, remaining)
	if bound < 0 {
		return nil, "", "file_total_too_large"
	}
	var data []byte
	var err error
	var origin string
	if raw, ok := part.Data["raw"].(string); ok {
		if len(raw) > base64.StdEncoding.EncodedLen(bound) {
			return nil, "", "file_too_large"
		}
		if strings.ContainsAny(raw, "\r\n") {
			return nil, "", "invalid_file_part"
		}
		data, err = base64.StdEncoding.DecodeString(raw)
		if err != nil {
			return nil, "", "invalid_file_part"
		}
	} else if uri, ok := part.Data["url"].(string); ok {
		if bound == 0 {
			return nil, "", "file_total_too_large"
		}
		var typ string
		data, _, typ, err = s.ExternalGateway.FetchFile(ctx, uri, bound)
		if err != nil {
			return nil, "", "file_fetch_failed"
		}
		if typ != "" && typ != "application/octet-stream" && typ != media {
			return nil, "", "invalid_file_part"
		}
		u, err := url.Parse(uri)
		if err != nil || u.User != nil || u.Scheme != "https" || u.Host == "" {
			return nil, "", "invalid_file_part"
		}
		origin = "https://" + u.Host
	} else {
		return nil, "", "invalid_file_part"
	}
	if len(data) > bound {
		return nil, "", "file_too_large"
	}
	return data, origin, ""
}

// Stage under fresh object keys outside the DB transaction. The final lease
// check publishes the typed ToolFile and Call receipt together.
func (s *Service) stageExternalCallFiles(ctx context.Context, c *domain.ExternalCommand) string {
	v := c.Run
	files, slots := domain.ExternalCallParts(c.Receipt.Parts)
	if len(files) == 0 {
		return ""
	}
	limits := s.Auth.Config.ExternalAgents.Limits
	if len(files) > limits.Files.Count {
		return "too_many_files"
	}
	if s.PackageStorage == nil || s.ExternalCallGrant == nil {
		return "external_file_store_failed"
	}
	deadline := time.Now().Add(time.Duration(limits.Timeout) * time.Second)
	if deadline.After(v.Logical) {
		deadline = v.Logical
	}
	ioCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if _, err := s.ExternalCallGrant(ioCtx, v.ID); err != nil {
		return "permission_denied"
	}
	connection, err := s.Apps.RuntimeConnection(ioCtx, v.Scope(), v.Revision)
	if err != nil {
		return "credential_unavailable"
	}
	var token string
	if connection.AuthType == "bearer" {
		cred, err := s.Apps.ExternalSecret(ioCtx, v.Scope(), v.Revision, "", true)
		if err != nil {
			return "credential_unavailable"
		}
		token = cred.Plain
	} else if connection.AuthType != "none" {
		return "credential_unavailable"
	}
	remaining := limits.Files.Total
	for i, part := range files {
		if ioCtx.Err() != nil {
			return "file_io_deadline_exceeded"
		}
		name, _ := part.Data["filename"].(string)
		media, _ := part.Data["mediaType"].(string)
		media = domain.ExternalMediaType(media)
		if part.Group == "" || strings.TrimSpace(name) == "" || name == "." || name == ".." || utf8.RuneCountInString(name) > 255 || strings.ContainsAny(name, "/\\\x00\r\n") {
			return "invalid_file_part"
		}
		data, origin, issue := s.externalPartBytes(ioCtx, part, media, remaining)
		if issue != "" {
			return issue
		}
		if token != "" && bytes.Contains(data, []byte(token)) {
			return "invalid_file_part"
		}
		remaining -= len(data)
		id := part.CallFileID(v)
		key := "agent-call/" + v.Owner.Tenant + "/" + id + "/" + domain.ExternalDigest(string(data)) + "/" + strings.ReplaceAll(uuid.NewString(), "-", "")
		if err := blob.SaveGenerated(ioCtx, s.PackageStorage, key, data); err != nil {
			return "external_file_store_failed"
		}
		c.Files = append(c.Files, domain.ExternalCallFile{ID: id, Key: key, Name: name, Media: media, Size: int32(len(data)), Origin: origin, Slot: slots[i]})
	}
	return ""
}
