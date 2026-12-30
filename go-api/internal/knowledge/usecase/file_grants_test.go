package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

type deploymentFiles struct {
	Uploads
	owner  domain.DeploymentUser
	called int
	known  domain.GrantFileRef
	saved  domain.Upload
}

func (d *deploymentFiles) DeploymentUser(context.Context, domain.FileGrantRequest) (domain.DeploymentUser, error) {
	d.called++
	return d.owner, nil
}
func (d *deploymentFiles) DeploymentUserExists(_ context.Context, u domain.DeploymentUser) (bool, error) {
	return u == d.owner, nil
}
func (d *deploymentFiles) DeploymentFiles(_ context.Context, u domain.DeploymentUser, refs []domain.GrantFileRef) (map[domain.GrantFileRef]domain.GrantedFile, error) {
	if u != d.owner {
		return nil, domain.ErrGrantFile
	}
	return map[domain.GrantFileRef]domain.GrantedFile{d.known: {GrantFileRef: d.known, Name: "picture.png"}}, nil
}

func TestDeploymentGrantFiles(t *testing.T) {
	now := time.Now()
	store := &deploymentFiles{known: domain.GrantFileRef{Kind: "upload", ID: uuid.NewString()}, owner: domain.DeploymentUser{Tenant: uuid.NewString(), App: uuid.NewString(), User: uuid.NewString()}}
	f := Files{Store: store, Preview: crypto.Preview{Secret: "local", Timeout: time.Minute}}
	other := domain.GrantFileRef{Kind: "tool", ID: store.known.ID}
	r := domain.FileGrantRequest{Subject: "user", Scopes: []string{"resolve"}, TTL: 7201, Files: []domain.GrantFileRef{other}}
	if _, err := f.MintDeploymentGrant(t.Context(), r, now); !errors.Is(err, domain.ErrGrantTTL) || store.called != 0 {
		t.Fatal(err)
	}
	r.TTL = 7200
	if _, err := f.MintDeploymentGrant(t.Context(), r, now); !errors.Is(err, domain.ErrGrantFile) {
		t.Fatal(err)
	}
	r.Files[0] = store.known
	r.Optional = []domain.GrantFileRef{store.known, other, store.known}
	data, err := f.MintDeploymentGrant(t.Context(), r, now)
	if err != nil {
		t.Fatal(err)
	}
	user, err := f.AuthorizeDeployment(data["grant"].(string), "resolve", now)
	if err != nil || user != store.owner {
		t.Fatal(err)
	}
	got, err := f.ResolveDeploymentFiles(t.Context(), user, r.Optional, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, items := range [][]domain.Object{data["optional_files"].([]domain.Object), got} {
		if len(items) != 3 || items[0]["name"] != "picture.png" || items[0]["url"] == items[2]["url"] || items[1]["ok"] != false || items[1]["error"] != "not_found" || items[1]["kind"] != nil || items[1]["url"] != nil {
			t.Fatal("response leaked or reordered files")
		}
	}
	user.User = uuid.NewString()
	if _, err := f.ResolveDeploymentFiles(t.Context(), user, nil, now); !errors.Is(err, domain.ErrGrantFile) {
		t.Fatal(err)
	}
}

func (d *deploymentFiles) InsertUpload(_ context.Context, app string, u domain.Upload) (domain.Upload, error) {
	if app != d.owner.App || u.Actor != d.owner.User || u.Tenant != d.owner.Tenant {
		return domain.Upload{}, domain.ErrForbidden
	}
	d.saved = u
	return u, nil
}

func TestDeploymentFileRemote(t *testing.T) {
	owner := domain.DeploymentUser{Tenant: uuid.NewString(), App: uuid.NewString(), User: uuid.NewString()}
	store := &deploymentFiles{owner: owner}
	f := Files{Store: store, Preview: crypto.Preview{Secret: "s", Timeout: time.Minute}, Objects: blob.Local{Root: t.TempDir()}, Limits: domain.UploadLimits{File: 1}}
	const uri = "https://example.test/remote.txt"
	var fetchErr error
	calls := 0
	fetch := func(_ context.Context, source string, limits domain.UploadLimits) (domain.FileInput, error) {
		calls++
		if source != uri || limits.File != 1 {
			t.Fatal(source, limits)
		}
		return domain.FileInput{Name: "remote.txt", Media: "text/plain", Data: []byte("hello")}, fetchErr
	}
	result, err := f.DeploymentRemote(t.Context(), owner, uri, fetch)
	if err != nil || store.saved.Source != uri || result["url"] != result["source_url"] || result["url"] == uri || result["url"] == nil || store.saved.Size != 5 {
		t.Fatal(err, result, store.saved)
	}
	fetchErr = domain.ErrTooLarge
	if _, err = f.DeploymentRemote(t.Context(), owner, uri, fetch); !errors.Is(err, domain.ErrTooLarge) {
		t.Fatal(err)
	}
	fetchErr = errors.New("unavailable")
	if _, err = f.DeploymentRemote(t.Context(), owner, uri, fetch); !errors.Is(err, domain.ErrRemoteUpload) {
		t.Fatal(err)
	}
	store.owner = domain.DeploymentUser{}
	if _, err = f.DeploymentRemote(t.Context(), owner, uri, fetch); !errors.Is(err, domain.ErrGrantFile) || calls != 3 {
		t.Fatal(err, calls)
	}
}
