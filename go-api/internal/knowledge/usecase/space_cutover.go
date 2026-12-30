package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"golang.org/x/sync/singleflight"
)

type SpaceCutovers interface {
	SpaceReady(context.Context, string) (bool, error)
	NextCutover(context.Context, string, *domain.CutoverReceipt) (*domain.CutoverCommand, error)
}

type WorkspaceActivation interface {
	List(context.Context, string, string) ([]domain.RemoteSpace, error)
	Cutover(context.Context, domain.CutoverCommand) (domain.CutoverAck, error)
}

type SpaceGate struct {
	Store   SpaceCutovers
	Remote  WorkspaceActivation
	pending singleflight.Group
}

// Require never caches a positive authorization. The in-flight group only
// joins concurrent initialization requests for the same workspace.
func (g *SpaceGate) Require(ctx context.Context, tenant string) error {
	if g == nil || g.Store == nil {
		return domain.ErrProductOperation
	}
	active, err := g.Store.SpaceReady(ctx, tenant)
	if err != nil {
		return domain.ErrProductOperation
	}
	if active {
		return nil
	}
	if g.Remote == nil {
		return domain.ErrProductOperation
	}
	result := g.pending.DoChan(tenant, func() (any, error) { return nil, g.initialize(ctx, tenant) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return domain.ErrProductOperation
		}
		return nil
	}
}

func (g *SpaceGate) initialize(ctx context.Context, tenant string) error {
	var receipt *domain.CutoverReceipt
	for range 32 {
		cmd, err := g.Store.NextCutover(ctx, tenant, receipt)
		if err != nil || cmd == nil {
			return err
		}
		expected, err := domain.EmptyCutover(tenant, cmd.Operation, cmd.Revision)
		if err != nil || *cmd != expected {
			return domain.ErrProductOperation
		}
		verifyEmpty := func() error {
			if cmd.Operation != domain.FreezeWorkspace {
				return nil
			}
			rows, err := g.Remote.List(ctx, tenant, cmd.Control)
			if err != nil || len(rows) > 0 {
				return domain.ErrProductOperation
			}
			return nil
		}
		if err = verifyEmpty(); err != nil {
			return err
		}
		ack, err := g.Remote.Cutover(ctx, *cmd)
		if err != nil || !ack.Valid() {
			return domain.ErrProductOperation
		}
		if err = verifyEmpty(); err != nil {
			return err
		}
		receipt = &domain.CutoverReceipt{Command: *cmd, Ack: ack}
	}
	return domain.ErrProductOperation
}
