package usecase

import (
	"context"
	"encoding/json"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Checkpoints include the variable pool, including tenant secrets. Only the
// protected blob may go into a job or an object store. Bind it to the owner.
type snapshot struct {
	Owner     domain.RunOwner
	Data      json.RawMessage
	Unchecked string `json:",omitempty"`
}

func protect(ctx context.Context, v provider.Vault, owner domain.RunOwner, data []byte) ([]byte, error) {
	return seal(ctx, v, snapshot{Owner: owner, Data: data})
}

func seal(ctx context.Context, v provider.Vault, state snapshot) ([]byte, error) {
	if v == nil || len(state.Data) == 0 {
		return nil, engine.ErrCheckpoint
	}
	b, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	encoded, err := v.Encrypt(ctx, state.Owner.Tenant, provider.Credentials{"state": string(b)}, []string{"state"})
	if err != nil {
		return nil, err
	}
	return []byte(encoded), nil
}

func restore(ctx context.Context, v provider.Vault, owner domain.RunOwner, data []byte) ([]byte, error) {
	s, err := unseal(ctx, v, owner, data)
	return s.Data, err
}

func unseal(ctx context.Context, v provider.Vault, owner domain.RunOwner, data []byte) (snapshot, error) {
	if v == nil || len(data) == 0 {
		return snapshot{}, engine.ErrCheckpoint
	}
	decoded, err := v.Decrypt(ctx, owner.Tenant, string(data), []string{"state"})
	if err != nil {
		return snapshot{}, engine.ErrCheckpoint
	}
	state, ok := decoded["state"].(string)
	var s snapshot
	if !ok || json.Unmarshal([]byte(state), &s) != nil || s.Owner != owner || len(s.Data) == 0 {
		return snapshot{}, engine.ErrCheckpoint
	}
	return s, nil
}

// Buffer only replayable work. Before a node can have an external effect
// commit the pending rows and mark the lease as unsafe to retry. Stream live
// from then until the next encrypted checkpoint clears the marker.
type delivery struct {
	output  *chatOutput
	store   JobStore
	vault   provider.Vault
	job     domain.Job
	pending []domain.Change
	live    bool
	failure error
}

func (d *delivery) Record(ctx context.Context, j domain.Job, c domain.Change) error {
	if d.failure != nil {
		return d.failure
	}
	d.pending = append(d.pending, c)
	d.live = d.live || c.Effect
	if d.live {
		return d.flush(ctx)
	}
	return nil
}
func (d *delivery) flush(ctx context.Context) error {
	if d.failure == nil && len(d.pending) > 0 {
		d.failure = d.store.RecordBatch(ctx, d.job, d.pending)
		d.pending = nil
	}
	return d.failure
}
func (d *delivery) save(ctx context.Context, data []byte) error {
	state := snapshot{Owner: d.job.Owner, Data: data}
	if d.output != nil {
		state.Unchecked = d.output.gate.Pending()
	}
	encrypted, err := seal(ctx, d.vault, state)
	if err != nil {
		d.failure = err
		return err
	}
	d.pending = append(d.pending, domain.Change{Progress: encrypted})
	d.live = false
	return d.flush(ctx)
}

// A container preview can consume environment secrets and values produced by
// earlier debug runs. Freeze them under the same owner binding as checkpoints.
func SealDebugPool(ctx context.Context, v provider.Vault, o domain.RunOwner, p *engine.Pool) (json.RawMessage, error) {
	data, err := p.Snapshot()
	if err != nil {
		return nil, err
	}
	return protect(ctx, v, o, data)
}

func OpenDebugPool(ctx context.Context, v provider.Vault, j domain.Job, link func(context.Context, engine.File) (string, error)) (*engine.Pool, error) {
	data, err := restore(ctx, v, j.Owner, j.Arguments)
	if err != nil {
		return nil, err
	}
	return engine.RestoreInputs(ctx, data, link)
}
