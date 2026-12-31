package telemetry

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

// SweepPayloads uses the UTC date in the 1.21.1 delivery key. The pre-upgrade
// ops_trace tree belongs to its own queue even after a deployment switch.
func SweepPayloads(ctx context.Context, objects blob.Store, now time.Time) error {
	const root = "trace_payloads"
	keys, err := objects.ListTree(ctx, root)
	if err != nil {
		return err
	}
	cutoff := now.UTC().AddDate(0, 0, -2).Format(time.DateOnly)
	var failed int
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		relative, ok := strings.CutPrefix(key, root+"/")
		if !ok {
			continue
		}
		day, _, ok := strings.Cut(relative, "/")
		if !ok || day >= cutoff {
			continue
		}
		if parsed, err := time.Parse(time.DateOnly, day); err != nil || parsed.Year() < 1 {
			continue
		}
		if err := objects.Remove(ctx, key); err != nil {
			failed++
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("failed to remove %d expired trace payloads", failed)
	}
	return nil
}
