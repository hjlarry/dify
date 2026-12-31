package usecase

import (
	"context"
	"errors"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (f Files) MintDeploymentGrant(ctx context.Context, r domain.FileGrantRequest, now time.Time) (domain.Object, error) {
	expiry, err := r.Expiry(now.Unix())
	if err != nil {
		return nil, err
	}
	user, err := f.Store.DeploymentUser(ctx, r)
	if err != nil {
		return nil, err
	}
	files, err := f.Store.DeploymentFiles(ctx, user, slices.Concat(r.Files, r.Optional))
	if err != nil {
		return nil, err
	}
	required := make([]domain.GrantedFile, len(r.Files))
	for i, ref := range r.Files {
		file, ok := files[ref]
		if !ok {
			return nil, domain.ErrGrantFile
		}
		required[i] = file
	}
	token, err := f.grantToken(user, r.Scopes, expiry)
	if err != nil {
		return nil, err
	}
	optional, err := f.deploymentLinks(r.Optional, files, now)
	if err != nil {
		return nil, err
	}
	l := f.Limits
	return domain.Object{
		"grant": token, "expires_at": expiry, "files": required, "optional_files": optional,
		"limits": domain.Object{"file_size_limit": l.File, "image_file_size_limit": l.Image, "audio_file_size_limit": l.Audio,
			"video_file_size_limit": l.Video, "workflow_file_upload_limit": l.Workflow, "batch_count_limit": l.BatchCount},
	}, nil
}

func (f Files) requireDeploymentUser(ctx context.Context, user domain.DeploymentUser) error {
	present, err := f.Store.DeploymentUserExists(ctx, user)
	if err != nil {
		return err
	}
	if !present {
		return domain.ErrGrantFile
	}
	return nil
}

func (f Files) ResolveDeploymentFiles(ctx context.Context, user domain.DeploymentUser, refs []domain.GrantFileRef, now time.Time) ([]domain.Object, error) {
	if len(refs) > domain.MaxGrantFiles {
		return nil, domain.ErrGrantCount
	}
	if err := f.requireDeploymentUser(ctx, user); err != nil {
		return nil, err
	}
	files, err := f.Store.DeploymentFiles(ctx, user, refs)
	if err != nil {
		return nil, err
	}
	return f.deploymentLinks(refs, files, now)
}

// Return exactly one result per input, including duplicate references. A
// missing or inaccessible file never discloses its kind, name or owner.
func (f Files) deploymentLinks(refs []domain.GrantFileRef, files map[domain.GrantFileRef]domain.GrantedFile, now time.Time) ([]domain.Object, error) {
	out := make([]domain.Object, len(refs))
	for i, ref := range refs {
		file, ok := files[ref]
		if !ok {
			out[i] = domain.Object{"id": ref.ID, "ok": false, "error": "not_found", "kind": nil, "name": nil, "size": nil, "extension": nil, "mime_type": nil, "url": nil, "internal_url": nil}
			continue
		}
		external, internal, err := f.contentURLs(ref, now)
		if err != nil {
			return nil, err
		}
		out[i] = domain.Object{"id": ref.ID, "ok": true, "error": nil, "kind": ref.Kind, "name": file.Name, "size": file.Size, "extension": file.Extension, "mime_type": file.Media, "url": external, "internal_url": internal}
	}
	return out, nil
}

// DeploymentContent serves an independently expiring URL. The kind and ID
// come from the signed claims. A tool file owned by an Agent run stays private.
func (f Files) DeploymentContent(ctx context.Context, id, token string, now time.Time) (domain.Upload, io.ReadCloser, error) {
	var u domain.Upload
	kind, err := f.contentKind(token, id, now)
	if err != nil {
		return u, nil, err
	}
	var tenant string
	if kind == "tool" {
		tenant, err = f.Store.SignedToolTenant(ctx, id)
		if err == nil {
			u, err = f.Store.ToolFile(ctx, tenant, id)
		}
	} else {
		tenant, err = f.Store.SignedTenant(ctx, id)
		if err == nil {
			u, err = f.Store.Upload(ctx, tenant, id)
		}
	}
	if errors.Is(err, domain.ErrPreview) || errors.Is(err, domain.ErrFile) {
		return u, nil, domain.ErrGrantFile
	}
	if err != nil {
		return u, nil, err
	}
	if kind == "tool" {
		if u.AgentRun != "" || tenant == "" || !strings.HasPrefix(u.Key, "tools/"+tenant+"/") || path.Clean(u.Key) != u.Key {
			return u, nil, domain.ErrGrantFile
		}
	} else if !u.Readable() {
		return u, nil, domain.ErrGrantFile
	}
	stream, size, err := f.Objects.Stream(ctx, u.Key)
	if err != nil {
		return u, nil, domain.ErrGrantFile
	}
	if u.Size <= 0 && size >= 0 {
		u.Size = size
	}
	if u.Size < 0 || size >= 0 && size != u.Size {
		_ = stream.Close()
		return u, nil, domain.ErrGrantFile
	}
	return u, stream, nil
}
