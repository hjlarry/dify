package usecase

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

func TestFileGrantTokens(t *testing.T) {
	f := Files{Preview: crypto.Preview{Secret: "local", Timeout: 300 * time.Second}, BaseURL: "https://files.test", InternalURL: "https://internal.test/"}
	now := time.Unix(1800000000, 0)
	owner := domain.DeploymentUser{Tenant: uuid.NewString(), App: uuid.NewString(), User: uuid.NewString()}
	grant, err := f.grantToken(owner, []string{"resolve", "produce"}, now.Unix()+60)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.AuthorizeDeployment(grant, "produce", now.Add(59*time.Second)); err != nil || got != owner {
		t.Fatal(err)
	}
	if _, err := f.AuthorizeDeployment(grant, "upload", now); !errors.Is(err, domain.ErrGrantScope) {
		t.Fatal(err)
	}
	if _, err := f.AuthorizeDeployment(grant, "resolve", now.Add(time.Minute)); !errors.Is(err, domain.ErrInvalidGrant) {
		t.Fatal(err)
	}
	for _, scopes := range [][]string{nil, {"resolve", "bad"}} {
		invalid, _ := f.grantToken(owner, scopes, now.Unix()+60)
		if _, err := f.AuthorizeDeployment(invalid, "resolve", now); !errors.Is(err, domain.ErrInvalidGrant) {
			t.Fatal(err)
		}
	}
	file := domain.GrantFileRef{ID: uuid.NewString(), Kind: "tool"}
	external, internal, err := f.contentURLs(file, now)
	if err != nil {
		t.Fatal(err)
	}
	path := "/files/appdeploy/" + file.ID + "/content?token="
	one, ok := strings.CutPrefix(external, f.BaseURL+path)
	two, found := strings.CutPrefix(internal, "https://internal.test"+path)
	if !ok || !found || one == two {
		t.Fatal("independent content tokens required")
	}
	for _, token := range []string{one, two} {
		if kind, err := f.contentKind(token, file.ID, now); err != nil || kind != file.Kind {
			t.Fatal(err)
		}
		if _, err := f.contentKind(token, uuid.NewString(), now); !errors.Is(err, domain.ErrGrantFile) {
			t.Fatal(err)
		}
		if _, err := f.contentKind(token, file.ID, now.Add(f.Preview.Timeout)); !errors.Is(err, domain.ErrInvalidGrant) {
			t.Fatal(err)
		}
		if _, err := f.AuthorizeDeployment(token, "upload", now); !errors.Is(err, domain.ErrInvalidGrant) {
			t.Fatal(err)
		}
	}
	if _, err := f.contentKind(grant, file.ID, now); !errors.Is(err, domain.ErrInvalidGrant) {
		t.Fatal(err)
	}
}
