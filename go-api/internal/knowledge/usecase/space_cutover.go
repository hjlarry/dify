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
		ack, err := executeWorkspaceCommand(ctx, g.Remote, *cmd)
		if err != nil {
			return err
		}
		receipt = &domain.CutoverReceipt{Command: *cmd, Ack: ack}
	}
	return domain.ErrProductOperation
}

type WorkspaceTransitions interface {
	TransitionWorkspace(context.Context, domain.CutoverRequest, *domain.CutoverReceipt) (domain.CutoverCommand, error)
}

func AdvanceWorkspace(ctx context.Context, store WorkspaceTransitions, remote WorkspaceActivation, r domain.CutoverRequest) error {
	if remote == nil {
		return domain.ErrProductOperation
	}
	cmd, err := store.TransitionWorkspace(ctx, r, nil)
	if err != nil {
		return err
	}
	ack, err := executeWorkspaceCommand(ctx, remote, cmd)
	if err != nil {
		return err
	}
	_, err = store.TransitionWorkspace(ctx, r, &domain.CutoverReceipt{Command: cmd, Ack: ack})
	return err
}

func executeWorkspaceCommand(ctx context.Context, remote WorkspaceActivation, cmd domain.CutoverCommand) (domain.CutoverAck, error) {
	anchor, _ := domain.ActivationAnchor(cmd.Tenant)
	verifyEmpty := func() error {
		if cmd.Operation != domain.FreezeWorkspace || cmd.Control != anchor {
			return nil
		}
		rows, err := remote.List(ctx, cmd.Tenant, cmd.Control)
		if err != nil || len(rows) > 0 {
			return domain.ErrProductOperation
		}
		return nil
	}
	if err := verifyEmpty(); err != nil {
		return domain.CutoverAck{}, err
	}
	ack, err := remote.Cutover(ctx, cmd)
	if err != nil || !ack.Valid() {
		return domain.CutoverAck{}, domain.ErrProductOperation
	}
	return ack, verifyEmpty()
}
