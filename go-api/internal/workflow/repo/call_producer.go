package repo

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// FileOwner may be used after checking a parent capability or a signed
// ticket. A child opening its first ticket must also present its dispatch.
func (s Runs) FileOwner(ctx context.Context, launch, native, child, token string, live bool) (domain.CallFileOwner, error) {
	var empty domain.CallFileOwner
	if !domain.CallUUID(native) || launch != "" && !domain.CallUUID(launch) {
		return empty, domain.ErrCallFileDenied
	}
	var row sqlc.AgentCallParentRun
	var err error
	q := sqlc.New(s.Pool)
	if child == "" {
		if launch == "" || token != "" {
			return empty, domain.ErrCallFileDenied
		}
		row, err = q.BoundAgentCallRun(ctx, sqlc.BoundAgentCallRunParams{Launch: launch, Native: native})
	} else {
		if !domain.CallUUID(child) || launch == "" && token == "" {
			return empty, domain.ErrCallFileDenied
		}
		row, err = q.AgentWorkOwner(ctx, child)
	}
	if err != nil {
		return empty, noRow(err, domain.ErrCallFileDenied)
	}
	p, err := callParent(row)
	if err != nil || launch != "" && p.ID != launch {
		return empty, domain.ErrCallFileDenied
	}
	o := domain.CallFileOwner{Parent: p, Native: native, Child: child, Context: p.Conversation}
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		c, err := checkProducer(ctx, sqlc.New(tx), o, live)
		if err != nil {
			return err
		}
		if child != "" {
			if token != "" && (!c.row.DispatchToken.Valid || c.row.DispatchToken.String() != token) {
				return domain.ErrCallFileDenied
			}
			o.Context = c.row.ContextID.String()
		}
		return nil
	})
	if err != nil {
		return empty, err
	}
	if !o.Valid() {
		return empty, domain.ErrCallFileDenied
	}
	return o, nil
}

func checkProducer(ctx context.Context, q *sqlc.Queries, o domain.CallFileOwner, live bool) (lockedCall, error) {
	p := o.Parent
	var c lockedCall
	if o.Child == "" {
		if !o.Valid() {
			return c, domain.ErrCallFileDenied
		}
		if !live {
			return c, nil
		}
		if err := lockCallWorkflow(ctx, q, p); err != nil {
			return c, err
		}
		current, err := lockCallOwner(ctx, q, p)
		if err != nil {
			return c, err
		}
		if current.Sealed || current.Closed || !time.Now().Before(current.Deadline) {
			return c, domain.ErrCallFileDenied
		}
		return c, nil
	}
	c, err := lockAgentCall(ctx, q, p, o.Child)
	if err != nil {
		return c, err
	}
	native, err := uuid.Parse(optionalValue(c.row.ExecutionRef))
	if err != nil || native.String() != o.Native || c.row.TargetKind != "dify" && c.row.TargetKind != "temporary" || live && !c.feedable(time.Now()) {
		return c, domain.ErrCallFileDenied
	}
	return c, nil
}

type CallWriter struct {
	Runs  Runs
	Owner domain.CallFileOwner
}

func (s CallWriter) CreateToolFile(ctx context.Context, j domain.Job, f knowledge.Upload) error {
	p := s.Owner.Parent
	if !s.Owner.Valid() || j.Owner.Tenant != p.Tenant || j.Owner.User != p.User || j.Owner.Role != p.Role || (s.Owner.Child != "" || p.Surface == "agent_app") && j.Owner.Conversation != s.Owner.Context || s.Owner.Child != "" && j.Task != s.Owner.Child {
		return domain.ErrCallFileDenied
	}
	return s.Runs.SaveCallFile(ctx, s.Owner, f)
}

func (s Runs) SaveCallFile(ctx context.Context, o domain.CallFileOwner, f knowledge.Upload) error {
	p := o.Parent
	if !o.Valid() || !domain.CallUUID(f.ID) || f.Tenant != p.Tenant || f.Actor != p.User || f.Size < 0 || f.Size > math.MaxInt32 || f.Name == "" || f.Key == "" || f.Media == "" {
		return domain.ErrCallFileDenied
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := checkProducer(ctx, q, o, true); err != nil {
			return err
		}
		return expectOne(q.CreateCallToolFile(ctx, sqlc.CreateCallToolFileParams{FileID: f.ID, Tenant: p.Tenant, Actor: p.User, Conversation: p.Conversation, ObjectKey: f.Key, Media: f.Media, Name: f.Name, Size: int32(f.Size), Native: o.Native}))
	})
}

func (s Runs) ChildMaterial(ctx context.Context, o domain.CallFileOwner, id string) error {
	if !o.Valid() || o.Child == "" || !domain.CallUUID(id) {
		return domain.ErrCallFileDenied
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		c, err := checkProducer(ctx, q, o, true)
		if err != nil {
			return err
		}
		groups, err := q.CallSupplementMaterials(ctx, sqlc.CallSupplementMaterialsParams{Tenant: o.Parent.Tenant, CallID: o.Child})
		if err != nil {
			return err
		}
		for _, raw := range append(groups, c.row.MaterialIds) {
			var refs []string
			if json.Unmarshal(raw, &refs) != nil {
				return domain.ErrCallFileDenied
			}
			for _, ref := range refs {
				if actual, err := domain.MaterialID(ref); err == nil && actual == id {
					return nil
				}
			}
		}
		return domain.ErrCallFileDenied
	})
}

func (s Runs) NestedDelivery(ctx context.Context, o domain.CallFileOwner, id string) (bool, error) {
	if !o.Valid() || o.Child == "" || !domain.CallUUID(id) {
		return false, domain.ErrCallFileDenied
	}
	return sqlc.New(s.Pool).NestedCallDelivery(ctx, sqlc.NestedCallDeliveryParams{Tenant: o.Parent.Tenant, Root: o.Parent.Root, Child: o.Child, Native: o.Native, FileID: id})
}

type OutputPublication struct{ FileID, Launch, Native string }

func (s Runs) OutputPublications(ctx context.Context, p domain.Principal, run, step string, ids []string) ([]OutputPublication, error) {
	if s.Pool == nil || !p.Valid() || len(ids) == 0 || (step == "") == (run == "") || step != "" && (p.Role != "account" || !domain.CallUUID(step)) || run != "" && !domain.CallUUID(run) {
		return nil, domain.ErrCallFileDenied
	}
	rows, err := sqlc.New(s.Pool).AgentOutputPublications(ctx, sqlc.AgentOutputPublicationsParams{Tenant: p.Tenant, App: p.App, Actor: p.User, ActorRole: p.StoredRole(), RunID: run, Standalone: step, FileIds: ids})
	if err != nil {
		return nil, err
	}
	out := make([]OutputPublication, len(rows))
	for i, row := range rows {
		out[i] = OutputPublication{FileID: row.FileID, Launch: row.Launch, Native: row.Native}
	}
	return out, nil
}

func (s Runs) MediaLaunch(ctx context.Context, p domain.Principal, native string) (string, error) {
	if s.Pool == nil || !p.Valid() || !domain.CallUUID(native) {
		return "", domain.ErrCallFileDenied
	}
	ids, err := sqlc.New(s.Pool).ActiveMediaLaunch(ctx, sqlc.ActiveMediaLaunchParams{Tenant: p.Tenant, App: p.App, Actor: p.User, ActorRole: p.StoredRole(), Native: native})
	if err != nil || len(ids) != 1 {
		return "", domain.ErrCallFileDenied
	}
	return ids[0], nil
}
