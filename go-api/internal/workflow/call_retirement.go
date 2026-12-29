package workflow

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

var stagedUpload = regexp.MustCompile(`^[0-9a-f]{64}/[0-9a-f]{32}$`)
var toolExtension = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func stagedCallFile(f repo.RetiredFile) bool {
	if tail, ok := strings.CutPrefix(f.Key, "agent-call/"+f.Tenant+"/"+f.ID+"/"); ok {
		return stagedUpload.MatchString(tail)
	}
	ext, ok := strings.CutPrefix(f.Key, "tools/"+f.Tenant+"/"+f.ID+".")
	return ok && toolExtension.MatchString(ext)
}

// Terminal calls cannot publish or create files. Remove abandoned objects
// first so an interrupted pass can retry from the same database receipt.
// Concurrent workers may delete the same object, but only one removes the row.
func (s *Service) RetireCallFiles(ctx context.Context, after string) (string, int, error) {
	if s.Knowledge == nil || s.Knowledge.Files.Objects == nil {
		return "", 0, domain.ErrCallFileDenied
	}
	files, next, err := s.Runs.RetiredCallFiles(ctx, after)
	if err != nil {
		return after, 0, err
	}
	count := 0
	var failed error
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return after, count, err
		}
		if !stagedCallFile(f) {
			continue
		}
		err := s.Knowledge.Files.Objects.Remove(ctx, f.Key)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = errors.Join(failed, err)
			continue
		}
		removed, err := s.Runs.ForgetRetiredCallFile(ctx, f)
		if err != nil {
			failed = errors.Join(failed, err)
		} else if removed {
			count++
		}
	}
	return next, count, failed
}

func (s *Service) RunCallRetirement(ctx context.Context, logger *slog.Logger) error {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	cursor := ""
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			pass, cancel := context.WithTimeout(ctx, 55*time.Second)
			next, n, err := s.RetireCallFiles(pass, cursor)
			cancel()
			cursor = next
			if err != nil && ctx.Err() == nil {
				logger.Warn("some staged Agent files could not be retired", "removed", n)
			}
		}
	}
}
