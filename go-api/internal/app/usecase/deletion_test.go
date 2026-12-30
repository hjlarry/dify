package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

type clearedApp struct {
	domain.Deletions
	finished int
}

func (*clearedApp) CleanDeletionFiles(context.Context, domain.Deletion, func(context.Context, string) error) (int, error) {
	return 0, nil
}
func (*clearedApp) OwnsTraceFiles(context.Context, domain.Deletion) (bool, error) { return false, nil }
func (*clearedApp) CleanDeletionData(context.Context, domain.Deletion) (bool, error) {
	return true, nil
}
func (*clearedApp) CleanDeletionUploads(context.Context, domain.Deletion) (bool, error) {
	return true, nil
}
func (c *clearedApp) FinishDeletion(context.Context, domain.Deletion) (bool, error) {
	c.finished++
	return true, nil
}

func TestAppDeletionAccess(t *testing.T) {
	state := &clearedApp{}
	job := domain.Deletion{Tenant: "tenant", App: "app"}
	transient := errors.New("service unavailable")
	attempts := 0
	worker := DeletionWorker{Apps: state, Uploads: state, Objects: blob.Local{Root: t.TempDir()}, ClearAccess: func(_ context.Context, tenant, app string) error {
		if tenant != job.Tenant || app != job.App {
			t.Fatal(tenant, app)
		}
		attempts++
		if attempts == 1 {
			return transient
		}
		return nil
	}}
	if done, err := worker.clean(t.Context(), job); done || !errors.Is(err, transient) || state.finished != 0 {
		t.Fatal(done, err)
	}
	if done, err := worker.clean(t.Context(), job); !done || err != nil || state.finished != 1 || attempts != 2 {
		t.Fatal(done, err)
	}
}
