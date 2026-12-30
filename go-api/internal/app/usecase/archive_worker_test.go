package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

type archiveClaim struct {
	domain.Store
	rows  []archive.Bundle
	task  archive.Task
	saved bool
}

func (s *archiveClaim) ArchiveIndex(context.Context, string, archive.Period) ([]archive.Bundle, error) {
	return s.rows, nil
}
func (s *archiveClaim) ArchiveDownloads(context.Context, string, []string) (map[string]archive.Task, error) {
	return map[string]archive.Task{s.task.ID: s.task}, nil
}
func (s *archiveClaim) FinishArchive(_ context.Context, t archive.Task) error {
	if s.task.Execution != t.Execution {
		return errors.New("execution changed")
	}
	s.task = t
	s.saved = true
	return nil
}

type archiveUpload struct {
	archive.Files
	after     func()
	discarded bool
}

func (f *archiveUpload) Prepare(ctx context.Context, _ archive.Task, _ []archive.Bundle, check func() error) (int64, error) {
	if err := check(); err != nil {
		return 0, err
	}
	f.after()
	return 175, ctx.Err()
}
func (f *archiveUpload) Discard(ctx context.Context, _ archive.Task) error {
	f.discarded = true
	return ctx.Err()
}

func TestArchivePublication(t *testing.T) {
	for _, scenario := range []string{"ready", "delete", "superseded", "shutdown", "lost"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			claim := &archiveClaim{rows: []archive.Bundle{{Period: archive.Period{Year: 2026, Month: 4}, Ref: archive.Ref{Shard: "00-of-01", Bundle: "abc"}}}}
			task, _ := archive.Group(claim.rows)[0].Queue("tenant", "actor", archive.Task{}, time.Now())
			claim.task = task.Claim(time.Now())
			leased := true
			upload := &archiveUpload{after: func() {
				switch scenario {
				case "delete":
					claim.rows[0].Deletion = archive.Pending
				case "superseded":
					claim.task = claim.task.Claim(time.Now())
				case "shutdown":
					cancel()
				case "lost":
					leased = false
					cancel()
				}
			}}
			s := Service{Apps: claim, Archives: upload}
			err := s.prepareArchive(ctx, claim.task, func() bool { return leased })
			switch scenario {
			case "ready":
				if err != nil || upload.discarded || !claim.saved || claim.task.Status != archive.Ready || *claim.task.Size != 175 {
					t.Fatal("ready", err)
				}
			case "delete":
				if err == nil || !upload.discarded || !claim.saved || claim.task.Status != archive.Failed {
					t.Fatal("published while deleting", err)
				}
			default:
				if err == nil || !upload.discarded || claim.saved {
					t.Fatal("overwrote a lost execution", err)
				}
			}
		})
	}
}
