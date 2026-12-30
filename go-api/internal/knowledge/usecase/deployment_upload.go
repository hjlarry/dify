package usecase

import (
	"context"
	"errors"
	"mime"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func deploymentExtension(name, media string, produced bool) string {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(strings.TrimLeft(path.Base(name), ".")), "."))
	if ext != "" || !produced {
		return ext
	}
	// Prefer the same extensions as Python for ambiguous MIME types.
	switch media {
	case "image/jpeg":
		return "jpg"
	case "text/plain":
		return "txt"
	case "application/octet-stream":
		return "bin"
	case "audio/mpeg":
		return "mp3"
	case "video/mp4":
		return "mp4"
	}
	if extensions, _ := mime.ExtensionsByType(media); len(extensions) > 0 {
		return strings.TrimPrefix(extensions[0], ".")
	}
	return "bin"
}

func (f Files) DeploymentLimit(name, media string, produced bool) int64 {
	ext := deploymentExtension(name, media, produced)
	return int64(f.Limits.SizeLimit(domain.FileKind(ext))) << 20
}

func (f Files) DeploymentUpload(ctx context.Context, owner domain.DeploymentUser, in domain.FileInput) (domain.Object, error) {
	if err := f.requireDeploymentUser(ctx, owner); err != nil {
		return nil, err
	}
	return f.storeDeployment(ctx, owner, in)
}

func (f Files) DeploymentRemote(ctx context.Context, owner domain.DeploymentUser, uri string, fetch func(context.Context, string, domain.UploadLimits) (domain.FileInput, error)) (domain.Object, error) {
	if err := f.requireDeploymentUser(ctx, owner); err != nil {
		return nil, err
	}
	in, err := fetch(ctx, uri, f.Limits)
	if errors.Is(err, domain.ErrTooLarge) {
		return nil, err
	}
	if err != nil {
		return nil, domain.ErrRemoteUpload
	}
	in.Source = uri
	return f.storeDeployment(ctx, owner, in)
}

func (f Files) storeDeployment(ctx context.Context, owner domain.DeploymentUser, in domain.FileInput) (domain.Object, error) {
	file, err := f.SaveVisitor(ctx, owner.Tenant, owner.App, owner.User, in, false)
	if errors.Is(err, domain.ErrForbidden) {
		return nil, domain.ErrGrantFile
	}
	if err != nil {
		return nil, err
	}
	external, _, err := f.contentURLs(domain.GrantFileRef{Kind: "upload", ID: file.ID}, time.Now())
	if err != nil {
		return nil, err
	}
	result := file.Response()
	result["source_url"] = external
	if in.Source != "" {
		result["url"] = external
	}
	return result, nil
}

func (f Files) DeploymentProduct(ctx context.Context, owner domain.DeploymentUser, in domain.FileInput) (domain.Object, error) {
	if err := f.requireDeploymentUser(ctx, owner); err != nil {
		return nil, err
	}
	if in.Name == "" {
		return nil, domain.ErrFileName
	}
	if !utf8.ValidString(in.Name) || strings.ContainsAny(in.Name, "/\\\x00\r\n") {
		return nil, domain.ErrFileRequest
	}
	ext := deploymentExtension(in.Name, in.Media, true)
	if len(ext) > 40 || strings.ContainsAny(ext, "/\\\t ") {
		return nil, domain.ErrType
	}
	if int64(len(in.Data)) > f.DeploymentLimit(in.Name, in.Media, true) {
		return nil, domain.ErrTooLarge
	}
	if !strings.Contains(in.Name, ".") {
		in.Name += "." + ext
	}
	file := domain.Upload{ID: uuid.NewString(), Tenant: owner.Tenant, Actor: owner.User, Name: in.Name, Size: int64(len(in.Data)), Media: in.Media, Extension: ext}
	file.Key = "tools/" + file.Tenant + "/" + file.ID + "." + ext
	if err := f.PersistTool(ctx, file, in.Data, f.Store.SaveDeploymentTool); err != nil {
		return nil, err
	}
	external, internal, err := f.contentURLs(domain.GrantFileRef{Kind: "tool", ID: file.ID}, time.Now())
	if err != nil {
		return nil, err
	}
	return domain.Object{"id": file.ID, "name": file.Name, "size": file.Size, "mime_type": file.Media, "url": external, "internal_url": internal}, nil
}
