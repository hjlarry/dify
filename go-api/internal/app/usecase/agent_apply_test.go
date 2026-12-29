package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type buildWrite struct {
	domain.Store
	err     error
	deleted bool
}

func (b *buildWrite) PrepareBuildApply(context.Context, domain.Scope) (domain.BuildSource, error) {
	return domain.BuildSource{Binding: "current", Config: "{}"}, nil
}
func (b *buildWrite) CheckComposerApps(context.Context, string, []string) error { return nil }
func (b *buildWrite) ApplyBuild(context.Context, domain.Scope, domain.BuildSource, domain.BuildHome) (domain.AgentDraft, error) {
	return domain.AgentDraft{}, b.err
}
func (b *buildWrite) CheckpointHome(context.Context, run.AgentHomeRequest) (string, error) {
	return "private", nil
}
func (b *buildWrite) DeleteHome(context.Context, string) error { b.deleted = true; return nil }

func TestAgentBuildCompensation(t *testing.T) {
	for _, tc := range []struct {
		err     error
		deleted bool
	}{
		{nil, false}, {domain.ErrAgentChanged, true}, {errors.New("write failed"), true},
		{errors.Join(domain.ErrApplyCommit, context.DeadlineExceeded), false},
	} {
		store := &buildWrite{err: tc.err}
		s := Service{Auth: &accounts.Console{}, Apps: store, AgentHomes: store}
		_, err := s.ApplyBuild(t.Context(), domain.Scope{})
		if !errors.Is(err, tc.err) || store.deleted != tc.deleted {
			t.Fatalf("err=%v deleted=%t", err, store.deleted)
		}
	}
}
