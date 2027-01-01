package usecase

import (
	"context"
	"encoding/base64"
	"errors"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

func (s *Service) externalFileLimit(media string) (int, string) {
	files := s.Auth.Config.ExternalAgents.Limits.Files
	ext := map[string]string{"application/pdf": "pdf", "text/plain": "txt", "text/markdown": "md", "image/jpeg": "jpg", "image/png": "png"}[media]
	if ext == "" {
		return -1, ""
	}
	if strings.HasPrefix(media, "image/") {
		return min(files.Image, files.Total), ext
	}
	return min(files.Document, files.Total), ext
}

func (s *Service) storeExternalFile(ctx context.Context, sc domain.Scope, f domain.ExternalFile, data []byte) (domain.ExternalFile, error) {
	limits := s.Auth.Config.ExternalAgents.Limits.Files
	f.Media = domain.ExternalMediaType(f.Media)
	maximum, ext := s.externalFileLimit(f.Media)
	if len(data) > maximum || f.Name == "" || utf8.RuneCountInString(f.Name) > 255 || strings.ContainsAny(f.Name, "/\\\x00\r\n") {
		return f, domain.ErrExternalInput
	}
	if f.Media == "image/jpeg" && strings.HasSuffix(strings.ToLower(f.Name), ".jpeg") {
		ext = "jpeg"
	}
	f.Size, f.Extension, f.Digest = len(data), ext, domain.ExternalDigest(string(data))
	f.ID, f.File, f.Key = uuid.NewString(), uuid.NewString(), "upload_files/"+sc.Tenant+"/"+uuid.NewString()+"."+ext
	f.Storage, f.Tenant, f.Agent, f.Owner = s.PackageStorage.Kind(), sc.Tenant, sc.Agent, sc.Account
	f.Value = map[string]any{"filename": f.Name}
	if f.Purpose == "output" {
		kind := "document"
		if strings.HasPrefix(f.Media, "image/") {
			kind = "image"
		}
		f.Value = map[string]any{"dify_model_identity": "__dify__file__", "id": f.File, "tenant_id": sc.Tenant, "type": kind,
			"transfer_method": "local_file", "related_id": f.File, "upload_file_id": f.File,
			"filename": f.Name, "extension": ext, "mime_type": f.Media, "size": f.Size}
	}
	if err := s.Apps.PlanExternalFile(ctx, sc, &f, limits.Count, limits.Total); err != nil {
		return f, err
	}
	if err := blob.SaveGenerated(ctx, s.PackageStorage, f.Key, data); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return f, errors.Join(err, s.Apps.CompleteExternalFile(cleanup, sc, f, false))
	}
	return f, s.Apps.CompleteExternalFile(ctx, sc, f, true)
}

func (s *Service) ExternalUpload(ctx context.Context, sc domain.Scope, page, name, media, link string, data []byte) (domain.View, error) {
	cfg := s.Auth.Config.ExternalAgents
	if !cfg.Enabled {
		return nil, domain.ErrExternalDisabled
	}
	if !domain.ValidExternalPage(page) {
		return nil, domain.ErrExternalInput
	}
	if _, _, err := s.ExternalDetail(ctx, sc); err != nil {
		return nil, err
	}
	if link != "" {
		files := cfg.Limits.Files
		fetched, inferred, content, err := s.ExternalGateway.FetchFile(ctx, link, min(max(files.Document, files.Image), files.Total))
		if err != nil {
			return nil, err
		}
		if media == "" {
			media = content
		}
		if name == "" {
			name = inferred
			if _, ext := s.externalFileLimit(domain.ExternalMediaType(media)); ext != "" && path.Ext(name) == "" {
				name += "." + ext
			}
		}
		data = fetched
	}
	f, err := s.storeExternalFile(ctx, sc, domain.ExternalFile{Page: page, Name: name, Media: media, Purpose: "input", Role: "account",
		Expires: time.Now().UTC().Add(time.Duration(cfg.Limits.Unsubmitted) * time.Second)}, data)
	if err != nil {
		return nil, err
	}
	result, err := s.ExternalFileLink(ctx, sc, "input", f.ID, "", page, 0)
	if err != nil {
		return nil, err
	}
	result["lease_id"], result["filename"], result["media_type"], result["size"], result["expires_at"] = f.ID, f.Name, f.Media, f.Size, f.Expires
	return result, nil
}

func (s *Service) ExternalFileLink(ctx context.Context, sc domain.Scope, kind, resource, file, page string, generation int) (domain.View, error) {
	if _, err := s.ExternalAccess(ctx, sc, false, false); err != nil {
		return nil, err
	}
	f, err := s.Apps.ExternalFileAccess(ctx, sc, kind, resource, file, page, generation)
	if err != nil {
		return nil, err
	}
	claim := crypto.ExternalPreview{Kind: kind, Tenant: sc.Tenant, Actor: sc.Account, Agent: sc.Agent, Page: page, Generation: f.Generation, Resource: resource, File: f.File}
	uri, expiry := s.ExternalFiles.Preview.ExternalURI(claim, time.Now().UTC(), f.Expires)
	if uri == "" {
		return nil, domain.ErrAgentMissing
	}
	return domain.View{"file_id": f.File, "url": strings.TrimRight(s.ExternalFiles.BaseURL, "/") + uri, "url_expires_at": expiry}, nil
}

func (s *Service) ExternalPreview(ctx context.Context, claim crypto.ExternalPreview) bool {
	sc := domain.Scope{Tenant: claim.Tenant, Account: claim.Actor, Agent: claim.Agent}
	f, err := s.Apps.ExternalFileAccess(ctx, sc, claim.Kind, claim.Resource, claim.File, claim.Page, claim.Generation)
	if err != nil || claim.File != f.File {
		return false
	}
	sub := identity.ConsoleSubject{AccountID: sc.Account, Workspace: identity.Workspace{ID: sc.Tenant, Role: f.Role}}
	_, err = s.ExternalAccess(identity.WithConsole(ctx, sub), sc, false, false)
	return err == nil
}

func (s *Service) externalInputParts(ctx context.Context, v *domain.ExternalRun, connection domain.Connection) ([]map[string]any, error) {
	limits := s.Auth.Config.ExternalAgents.Limits.Files
	modes, _ := connection.Card["defaultInputModes"].([]any)
	if len(modes) == 0 {
		return nil, &domain.ExternalWireError{Code: "invalid_agent_card"}
	}
	parts := make([]map[string]any, 0, len(v.Parts))
	count, total := 0, 0
	for _, part := range v.Parts {
		if text, ok := part["text"].(string); ok {
			if !domain.AcceptsMode("text/plain", modes) {
				return nil, &domain.ExternalWireError{Code: "agent_text_mode_unsupported"}
			}
			parts = append(parts, map[string]any{"text": text, "mediaType": "text/plain"})
			continue
		}
		ref, _ := part["fileRef"].(map[string]any)
		id, _ := ref["file_id"].(string)
		count++
		if count > limits.Count {
			return nil, &domain.ExternalWireError{Code: "too_many_files"}
		}
		if id == "" {
			return nil, domain.ErrExternalInput
		}
		f, err := s.Apps.ExternalInput(ctx, v, id)
		if err != nil {
			return nil, err
		}
		media := domain.ExternalMediaType(f.Media)
		maxBytes, _ := s.externalFileLimit(media)
		total += f.Size
		switch {
		case maxBytes < 0:
			return nil, &domain.ExternalWireError{Code: "unsupported_file_type"}
		case f.Size > maxBytes || f.Size < 0:
			return nil, &domain.ExternalWireError{Code: "file_too_large"}
		case !domain.AcceptsMode(media, modes):
			return nil, &domain.ExternalWireError{Code: "agent_file_mode_unsupported"}
		case total > limits.Total:
			return nil, &domain.ExternalWireError{Code: "file_total_too_large"}
		}
		data, err := s.PackageStorage.Read(ctx, f.Key, int64(f.Size))
		if err != nil || len(data) != f.Size || f.Digest != "" && domain.ExternalDigest(string(data)) != f.Digest {
			return nil, domain.ErrExternalInput
		}
		parts = append(parts, map[string]any{"raw": base64.StdEncoding.EncodeToString(data), "filename": f.Name, "mediaType": media})
	}
	return parts, nil
}

func (s *Service) externalOutputs(ctx context.Context, v *domain.ExternalRun, receipt domain.ExternalReceipt) (map[string]any, error) {
	fields, values, files, err := v.Values(receipt.Parts)
	if err != nil {
		return nil, err
	}
	cfg := s.Auth.Config.ExternalAgents.Limits
	remaining, count := cfg.Files.Total, 0
	for _, field := range fields {
		group := files[field.Name]
		if len(group) == 0 {
			continue
		}
		if field.Kind == "file" && len(group) != 1 {
			return nil, domain.ErrExternalAmbiguous
		}
		stored := []any{}
		for _, part := range group {
			count++
			if count > cfg.Files.Count {
				return nil, &domain.ExternalWireError{Code: "too_many_files"}
			}
			media, _ := part.Data["mediaType"].(string)
			name, _ := part.Data["filename"].(string)
			data, _, issue := s.externalPartBytes(ctx, part, domain.ExternalMediaType(media), remaining)
			if issue != "" {
				return nil, &domain.ExternalWireError{Code: issue}
			}
			remaining -= len(data)
			page, _ := v.Job["page_session_id"].(string)
			expiry := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
			if v.Owner.Origin == "overview_test" {
				expiry = time.Now().UTC().Add(time.Duration(cfg.TestRetention) * time.Second)
			}
			f, err := s.storeExternalFile(ctx, v.Scope(), domain.ExternalFile{Invocation: v.ID, Page: page, Purpose: "output", Artifact: part.Artifact, Part: part.Index, Role: v.Owner.Role, Name: name, Media: media,
				Expires: expiry}, data)
			if err != nil {
				return nil, err
			}
			stored = append(stored, domain.StoredExternalFile(f.Value))
		}
		if field.Kind == "file" {
			values[field.Name] = stored[0]
		} else {
			values[field.Name] = stored
		}
	}
	return domain.MapExternalOutputs(fields, values)
}
