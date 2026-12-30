package transport_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

type importURL struct {
	fetches int
	content string
}

func (f *importURL) Download(ctx context.Context, url string, dst io.Writer, limit int64) (int64, error) {
	f.fetches++
	if limit <= 0 || url != "https://example.com/flow.yml" {
		return 0, errors.New("unexpected download")
	}
	n, err := io.WriteString(dst, f.content)
	return int64(n), err
}

func TestPreflightImportAndConfirm(t *testing.T) {
	f := setup(t)
	path := f.workflow("workflow")
	sc := domain.Scope{Account: f.account, Tenant: f.tenant}
	app := strings.Split(path, "/")[2]
	ctx := identity.WithConsole(t.Context(), identity.ConsoleSubject{AccountID: sc.Account, Workspace: identity.Workspace{ID: sc.Tenant, Role: "owner", Status: "normal"}})
	remote := &importURL{}
	svc := usecase.Service{Auth: f.auth, Apps: f.store, Remote: remote, Plugins: emptyInstallation{}}
	src := usecase.Source{ImportOptions: domain.ImportOptions{Target: app}, Mode: "yaml-url", URL: "https://example.com/flow.yml"}
	stale := "old"
	if _, _, err := svc.ImportDSL(ctx, sc, src, &stale); !errors.Is(err, domain.ErrImportStale) || remote.fetches != 0 {
		t.Fatal(remote.fetches, err)
	}
	f.call("POST", path+"/draft", firstDraft, 200)
	target := sc
	target.App = app
	_, hash, err := svc.ExportForEdit(ctx, target, "", false)
	if err != nil || hash == nil {
		t.Fatal(err)
	}
	if _, _, err := svc.ImportDSL(ctx, sc, src, &stale); !errors.Is(err, domain.ErrImportStale) || remote.fetches != 0 {
		t.Fatal(remote.fetches, err)
	}
	remote.content = "version: 1.0.0\napp: {name: Imported, mode: workflow}\nworkflow:\n  graph: " + draftGraph + "\n  environment_variables: [{id: token, name: NEW_KEY, value_type: secret, value: ''}]"
	pending, issues, err := svc.ImportDSL(ctx, sc, src, hash)
	if err != nil || len(issues) > 0 || remote.fetches != 1 || pending.Status != "pending" {
		t.Fatal(err, issues, remote.fetches, pending)
	}
	// Saving before confirmation invalidates the original token, without another fetch.
	remote.content = strings.Replace(remote.content, "1.0.0", "0.7.0", 1)
	done, issues, err := svc.ImportDSL(ctx, sc, src, hash)
	if err != nil || len(issues) > 0 || remote.fetches != 2 || done.Status != "completed" {
		t.Fatal(err, issues, remote.fetches, done)
	}
	current, err := f.store.Export(ctx, target, "", true)
	if err != nil || len(current.Workflow.Environment) != 1 || current.Workflow.Environment[0].Name != "NEW_KEY" || current.Workflow.Environment[0].Value != "unit-secret-123" {
		t.Fatal("stored secret was not preserved by id", err)
	}
	if _, err := svc.Confirm(ctx, sc, pending.ID); !errors.Is(err, domain.ErrImportStale) || remote.fetches != 2 {
		t.Fatal(remote.fetches, err)
	}
}
