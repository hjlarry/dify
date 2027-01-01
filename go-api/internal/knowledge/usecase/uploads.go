package usecase

import (
	"context"
	"crypto/sha3"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/document"
)

type Uploads interface {
	SaveDeploymentTool(ctx context.Context, file domain.Upload) error
	DeploymentUser(ctx context.Context, r domain.FileGrantRequest) (domain.DeploymentUser, error)
	DeploymentUserExists(ctx context.Context, user domain.DeploymentUser) (bool, error)
	DeploymentFiles(ctx context.Context, user domain.DeploymentUser, refs []domain.GrantFileRef) (map[domain.GrantFileRef]domain.GrantedFile, error)
	WorkspaceLogo(context.Context, string) (domain.Upload, error)
	SignedToolTenant(context.Context, string) (string, error)
	ToolFile(context.Context, string, string) (domain.Upload, error)
	ContentGrants(context.Context, string, []string, []string) ([]string, []string, error)
	MessageUpload(context.Context, string, string, string) (domain.Upload, error)
	InsertUpload(context.Context, string, domain.Upload) (domain.Upload, error)
	DiscardUpload(context.Context, domain.Upload) (bool, error)
	SignedTenant(context.Context, string) (string, error)
	Upload(context.Context, string, string) (domain.Upload, error)
}

type Files struct {
	ExternalPreview      func(context.Context, crypto.ExternalPreview) bool
	Store                Uploads
	Objects              blob.Store
	Limits               domain.UploadLimits
	Preview              crypto.Preview
	BaseURL, InternalURL string
	Extractor            document.Extractor
}

func (f Files) Save(ctx context.Context, a domain.Scope, input domain.FileInput, knowledge bool) (domain.Upload, error) {
	return f.save(ctx, a.Tenant, "", a.Account, "account", input, knowledge)
}

func (f Files) SaveVisitor(ctx context.Context, tenant, app, user string, input domain.FileInput, documentsOnly bool) (domain.Upload, error) {
	if uuid.Validate(app) != nil || input.Text {
		return domain.Upload{}, domain.ErrForbidden
	}
	// The WebApp's datasets source restricts the extension without granting
	// the Console's higher dataset upload limit.
	if documentsOnly {
		f.Limits.Knowledge = f.Limits.File
	}
	return f.save(ctx, tenant, app, user, "end_user", input, documentsOnly)
}

func (f Files) save(ctx context.Context, tenant, app, actor, role string, input domain.FileInput, knowledge bool) (domain.Upload, error) {
	u, err := f.Limits.Prepare(input, knowledge)
	if err != nil {
		return domain.Upload{}, err
	}
	return f.persist(ctx, tenant, app, actor, role, u, input)
}

func (f Files) persist(ctx context.Context, tenant, app, actor, role string, u domain.Upload, input domain.FileInput) (domain.Upload, error) {
	if uuid.Validate(tenant) != nil || uuid.Validate(actor) != nil {
		return domain.Upload{}, domain.ErrForbidden
	}
	u.ID, u.Tenant, u.Role, u.Actor = uuid.NewString(), tenant, role, actor
	u.Storage = f.Objects.Kind()
	u.Key = "upload_files/" + tenant + "/" + uuid.NewString() + "." + u.Extension
	if !input.Text {
		sum := sha3.Sum256(input.Data)
		u.Digest = hex.EncodeToString(sum[:])
	}
	if err := blob.SaveGenerated(ctx, f.Objects, u.Key, input.Data); err != nil {
		return domain.Upload{}, err
	}
	saved, err := f.Store.InsertUpload(ctx, app, u)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return domain.Upload{}, errors.Join(err, f.Objects.Remove(cleanup, u.Key))
	}
	return saved, nil
}

// Discard releases a fresh upload after a failed import. Caller-supplied
// upload IDs never enter this path. A committed document keeps its object.
func (f Files) Discard(ctx context.Context, u domain.Upload) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	discarded, err := f.Store.DiscardUpload(cleanup, u)
	if err != nil || !discarded {
		return err
	}
	return f.Objects.Remove(cleanup, u.Key)
}

func (f Files) Bytes(ctx context.Context, u domain.Upload) ([]byte, error) {
	if !u.Readable() {
		return nil, domain.ErrFile
	}
	b, err := f.Objects.Read(ctx, u.Key, u.Size)
	if err != nil || int64(len(b)) != u.Size {
		return nil, domain.ErrFile
	}
	return b, nil
}
func (f Files) URL(id, kind string, download bool) (string, error) {
	rel, err := f.Preview.URI(kind, id, download, time.Now())
	if err != nil {
		return "", err
	}
	return strings.TrimRight(f.BaseURL, "/") + rel, nil
}
func (f Files) Signed(ctx context.Context, id, kind, stamp, nonce, signature string) (domain.Upload, []byte, error) {
	var tenant string
	if strings.HasPrefix(nonce, "byoa.") {
		claim, ok := f.Preview.VerifyExternal(id, stamp, nonce, signature, time.Now())
		if !ok || kind != "file" || f.ExternalPreview == nil || !f.ExternalPreview(ctx, claim) {
			return domain.Upload{}, nil, domain.ErrPreview
		}
		tenant = claim.Tenant
	} else {
		if !f.Preview.Verify(kind, id, stamp, nonce, signature, time.Now()) {
			return domain.Upload{}, nil, domain.ErrPreview
		}
		var err error
		tenant, err = f.Store.SignedTenant(ctx, id)
		if err != nil {
			return domain.Upload{}, nil, domain.ErrPreview
		}
	}
	u, err := f.Store.Upload(ctx, tenant, id)
	if err != nil {
		return domain.Upload{}, nil, domain.ErrPreview
	}
	if kind == "image" && domain.FileKind(u.Extension) != "image" {
		return u, nil, domain.ErrType
	}
	data, err := f.Bytes(ctx, u)
	return u, data, err
}
func (f Files) Extract(ctx context.Context, u domain.Upload) (string, error) {
	if !f.Limits.Document(u.Extension) {
		return "", domain.ErrType
	}
	b, err := f.Bytes(ctx, u)
	if err != nil {
		return "", err
	}
	return f.Extractor.Extract(ctx, "."+u.Extension, u.Media, b)
}

// PersistTool writes the bytes first. Only remove them if the owner's
// transaction definitely did not commit, including on lost acknowledgements.
func (f Files) PersistTool(ctx context.Context, u domain.Upload, data []byte, write func(context.Context, domain.Upload) error) error {
	if f.Objects == nil || f.Store == nil || write == nil || uuid.Validate(u.ID) != nil || uuid.Validate(u.Tenant) != nil || u.Size != int64(len(data)) || u.Key != "tools/"+u.Tenant+"/"+u.ID+"."+u.Extension || strings.ContainsAny(u.Extension, "/\\") {
		return domain.ErrFile
	}
	if err := blob.SaveGenerated(ctx, f.Objects, u.Key, data); err != nil {
		return err
	}
	if err := write(ctx, u); err != nil {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		existing, readErr := f.Store.ToolFile(clean, u.Tenant, u.ID)
		if readErr == nil && existing.Key == u.Key {
			return nil
		}
		if errors.Is(readErr, domain.ErrFile) {
			err = errors.Join(err, f.Objects.Remove(clean, u.Key))
		}
		return err
	}
	return nil
}
