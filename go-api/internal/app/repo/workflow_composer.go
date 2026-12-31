package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) RequireComposerWorkflow(ctx context.Context, sc domain.Scope) error {
	_, err := sqlc.New(s.Pool).ComposerWorkflowApp(ctx, sqlc.ComposerWorkflowAppParams{Tenant: sc.Tenant, App: sc.App})
	return missing(err, domain.ErrMissing)
}

func (s *Store) WorkflowAgentImpact(ctx context.Context, sc domain.Scope, snapshot string) (domain.View, error) {
	if err := s.RequireComposerWorkflow(ctx, sc); err != nil {
		return nil, err
	}
	return snapshotImpact(ctx, sqlc.New(s.Pool), sc.Tenant, snapshot)
}

func snapshotImpact(ctx context.Context, q *sqlc.Queries, tenant, snapshot string) (domain.View, error) {
	bindings := []domain.View{}
	var id any
	if snapshot != "" {
		if uuid.Validate(snapshot) != nil {
			return nil, domain.ErrInvalid
		}
		rows, err := q.ComposerSnapshotImpact(ctx, sqlc.ComposerSnapshotImpactParams{Tenant: tenant, Snapshot: snapshot})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			bindings = append(bindings, domain.View{"app_id": row.App, "workflow_id": row.Workflow, "node_id": row.NodeID})
		}
		id = snapshot
	}
	return domain.View{"current_snapshot_id": id, "workflow_node_count": len(bindings), "bindings": bindings}, nil
}

type nodeEditor struct {
	sc       domain.Scope
	q        *sqlc.Queries
	node     string
	workflow sqlc.Workflow
	binding  sqlc.LockComposerBindingRow
}

func (s *Store) editNode(ctx context.Context, sc domain.Scope, node string, fn func(nodeEditor) error) error {
	return s.withApp(ctx, sc, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if !workflowApp(app.Mode) {
			return domain.ErrMissing
		}
		w, err := draftForUpdate(ctx, q, sc)
		if err != nil {
			return err
		}
		if !w.ID.Valid {
			return domain.ComposerParameterError("Draft workflow not found")
		}
		b, err := q.LockComposerBinding(ctx, sqlc.LockComposerBindingParams{Tenant: sc.Tenant, App: sc.App, Workflow: w.ID.String(), Node: node})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return fn(nodeEditor{sc: sc, q: q, node: node, workflow: w, binding: b})
	})
}

func (s *Store) WorkflowComposer(ctx context.Context, sc domain.Scope, node, snapshot string) (domain.View, error) {
	var v domain.View
	err := s.editNode(ctx, sc, node, func(n nodeEditor) error {
		state, err := n.read(ctx, snapshot)
		if err != nil {
			return err
		}
		v = state.Response()
		return nil
	})
	return v, err
}

func (n nodeEditor) read(ctx context.Context, snapshot string) (domain.NodeComposerState, error) {
	b := n.binding
	out := domain.NodeComposerState{App: n.sc.App, Workflow: n.workflow.ID.String(), Node: n.node, Revision: "0"}
	var err error
	if b.ID == "" {
		if snapshot != "" {
			return out, domain.ErrAgentVersion
		}
		out.Job, err = domain.StoredNodeJob("{}")
		if err != nil {
			return out, err
		}
		out.Soul, err = domain.NodeComposerSoul("", "")
		return out, err
	}
	out.Job, err = domain.StoredNodeJob(b.NodeJobConfig)
	if err != nil {
		return out, err
	}
	out.Binding = domain.View{"id": b.ID, "binding_type": b.BindingType, "agent_id": nil, "current_snapshot_id": nil, "workflow_id": out.Workflow, "node_id": n.node}
	if b.Agent != "" {
		out.Binding["agent_id"] = b.Agent
	}
	if b.Snapshot != "" {
		out.Binding["current_snapshot_id"] = b.Snapshot
	}
	rev, err := n.q.ReadComposerRevision(ctx, sqlc.ReadComposerRevisionParams{Tenant: n.sc.Tenant, Scope: "workflow:" + b.ID})
	if err != nil {
		return out, err
	}
	out.Revision = rev.Revision
	if b.Agent != "" {
		sc := n.sc
		sc.Agent = b.Agent
		e, err := lockEditor(ctx, n.q, sc)
		if err == nil {
			err = n.project(ctx, e, &out, snapshot)
		}
		if err != nil && !errors.Is(err, domain.ErrAgentMissing) {
			return out, err
		}
	}
	if out.Agent == nil {
		if snapshot != "" {
			return out, domain.ErrAgentVersion
		}
		out.Soul, err = domain.NodeComposerSoul("", "")
	}
	return out, err
}

func (e *agentEditor) ensureRuntimeApp(ctx context.Context, identity string) error {
	if e.active.Scope != "workflow_only" || e.active.Backing != "" {
		return nil
	}
	var m domain.Metadata
	if err := json.Unmarshal([]byte(identity), &m); err != nil {
		return err
	}
	m.Mode = "agent"
	app, err := createAppRecord(ctx, e.q, e.sc, m)
	if err != nil {
		return err
	}
	e.sc.App = app
	if err = linkModel(ctx, e.q, e.sc, nil); err != nil {
		return err
	}
	if err = requireAgentWrite(e.q.AttachAgentRuntimeApp(ctx, sqlc.AttachAgentRuntimeAppParams{Tenant: e.sc.Tenant, Agent: e.sc.Agent, App: app})); err != nil {
		return err
	}
	e.active.Backing = app
	e.active.App = app
	return nil
}

func (n nodeEditor) project(ctx context.Context, e agentEditor, out *domain.NodeComposerState, explicit string) error {
	b, q := n.binding, n.q
	inline := b.BindingType == "inline_agent"
	snapshot := explicit
	if inline {
		if e.active.Scope != "workflow_only" || e.active.OwnerApp != n.sc.App || e.active.Workflow != out.Workflow || e.active.Node != n.node {
			return domain.ErrAgentVersion
		}
		if snapshot == "" {
			snapshot = b.Snapshot
		}
	} else {
		if b.BindingType != "roster_agent" || e.active.Scope != "roster" {
			return domain.ErrAgentVersion
		}
		ids, err := q.ComposerCallTargets(ctx, sqlc.ComposerCallTargetsParams{Tenant: n.sc.Tenant, Targets: []string{b.Agent}})
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return domain.ErrAgentMissing
		}
		if snapshot == "" {
			snapshot = e.active.VersionID
		}
	}
	var raw, overlay string
	if snapshot != "" {
		v, err := q.NodeEditorVersion(ctx, sqlc.NodeEditorVersionParams{Tenant: n.sc.Tenant, Agent: b.Agent, Snapshot: snapshot})
		if err != nil && (!errors.Is(err, pgx.ErrNoRows) || explicit != "") {
			return missing(err, domain.ErrAgentVersion)
		}
		if err == nil {
			out.Snapshot = json.RawMessage(v.Metadata)
			out.Binding["current_snapshot_id"] = snapshot
			out.Impact, err = snapshotImpact(ctx, q, n.sc.Tenant, snapshot)
			if err != nil {
				return err
			}
			raw = v.ConfigSnapshot
			if inline && explicit == "" {
				d, err := e.draft(ctx, "")
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				if d.Base == snapshot {
					overlay = d.ConfigSnapshot
				}
			}
		}
	}
	head, err := q.AgentComposerHead(ctx, sqlc.AgentComposerHeadParams{Tenant: n.sc.Tenant, Agent: b.Agent})
	if err != nil {
		return err
	}
	out.Soul, err = domain.NodeComposerSoul(raw, overlay)
	if err != nil {
		return err
	}
	if err = json.Unmarshal([]byte(head.IdentityDoc), &out.Agent); err != nil {
		return err
	}
	if inline {
		if err = e.ensureRuntimeApp(ctx, head.IdentityDoc); err != nil {
			return err
		}
		out.Agent["backing_app_id"], out.Agent["hidden_app_backed"] = e.sc.App, true
		if err = ensureBuildThread(ctx, q, e.sc, &out.Build); err != nil {
			return err
		}
	} else {
		out.Revision = head.Revision
	}
	out.Backing = e.active.Backing
	return nil
}
