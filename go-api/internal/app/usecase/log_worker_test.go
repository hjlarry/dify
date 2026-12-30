package usecase

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

type exportWorkerStore struct {
	domain.Store
	behavior string
	task     domain.ExportTask
	finished int
	progress chan domain.ExportProgress
}

func (st *exportWorkerStore) ExportTarget(context.Context, domain.Scope, string, string) (domain.ExportTarget, error) {
	return domain.ExportTarget{App: "app", Mode: "workflow"}, nil
}
func (st *exportWorkerStore) WorkflowExport(ctx context.Context, sc domain.Scope, f domain.ExportFilters, write domain.ExportVisitor) (*domain.ExportCounts, error) {
	if err := write(domain.LogRow{Run: "run", Source: "api", Input: "input", Response: "ok", Status: "succeeded"}); err != nil {
		return nil, err
	}
	if st.behavior == "lost" || st.behavior == "shutdown" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &domain.ExportCounts{Rows: 1, Logs: 1}, nil
}
func (st *exportWorkerStore) RenewExport(ctx context.Context, t domain.ExportTask, p domain.ExportProgress) (bool, error) {
	select {
	case st.progress <- p:
	default:
	}
	switch st.behavior {
	case "lost":
		return p.Rows == 0, nil
	case "before upload":
		return p.Stage != "uploading", nil
	case "redis":
		return false, domain.ErrExportUnavailable
	}
	return true, nil
}
func (st *exportWorkerStore) FinishExport(ctx context.Context, t domain.ExportTask, ready bool) (domain.ExportTask, error) {
	st.finished++
	switch st.behavior {
	case "superseded":
		st.task.Attempt++
		return domain.ExportTask{}, domain.ErrExportLease
	case "lost reply":
		return domain.ExportTask{}, domain.ErrExportUnavailable
	}
	var err error
	st.task, err = t.Finish(ready, time.Now())
	return st.task, err
}
func (st *exportWorkerStore) GetExport(context.Context, domain.Scope, string, string, string) (domain.ExportTask, error) {
	return st.task, nil
}

type rejectedUpload struct{ blob.Store }

func (rejectedUpload) CreateFrom(context.Context, string, io.ReadSeeker) error {
	return io.ErrShortWrite
}

func TestLogExportLeaseAndFailure(t *testing.T) {
	for _, behavior := range []string{"ok", "lost", "shutdown", "before upload", "redis", "upload failed", "lost reply", "superseded"} {
		t.Run(behavior, func(t *testing.T) {
			task, err := domain.NewExportTask(domain.Scope{Tenant: "tenant", Account: "account"}, "workflow", "app", domain.ExportFilters{}, nil, nil, time.Now()).Claim("token", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			db := &exportWorkerStore{task: task, behavior: behavior, progress: make(chan domain.ExportProgress, 16)}
			local := blob.Local{Root: t.TempDir()}
			s := &Service{Apps: db, ExportStorage: local}
			if behavior == "upload failed" {
				s.ExportStorage = rejectedUpload{local}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if behavior == "shutdown" {
				go func() {
					for {
						select {
						case p := <-db.progress:
							if p.Stage == "writing" && p.Rows == 1 {
								cancel()
								return
							}
						case <-ctx.Done():
							return
						}
					}
				}()
			}
			err = s.executeExport(ctx, task, 5*time.Millisecond)
			raw, readErr := local.Read(t.Context(), task.ObjectKey(), 65536)
			if (readErr == nil) != (behavior == "ok" || behavior == "lost reply") {
				t.Fatal(readErr, err, string(raw))
			}
			switch behavior {
			case "ok":
				if err != nil || db.task.Status != "ready" || db.task.Progress.Stage != "uploading" || db.task.Progress.Rows != 1 || !strings.Contains(string(raw), "input") {
					t.Fatal(db.task, err, string(raw))
				}
			case "upload failed":
				if !errors.Is(err, io.ErrShortWrite) || db.task.Status != "failed" {
					t.Fatal(db.task, err)
				}
			case "lost reply":
				if !errors.Is(err, domain.ErrExportUnavailable) || db.finished != 1 {
					t.Fatal(db.finished, err)
				}
			case "superseded":
				if !errors.Is(err, domain.ErrExportLease) || db.finished != 1 {
					t.Fatal(db.finished, err)
				}
			case "shutdown":
				if !errors.Is(err, context.Canceled) || db.finished != 0 {
					t.Fatal(db.finished, err)
				}
			default:
				if !errors.Is(err, domain.ErrExportLease) || db.finished != 0 {
					t.Fatal(db.finished, err)
				}
			}
		})
	}
}
