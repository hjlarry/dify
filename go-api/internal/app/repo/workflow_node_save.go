package repo

import (
	"context"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (n nodeEditor) boundAgent(ctx context.Context) (agentEditor, error) {
	sc := n.sc
	sc.Agent = n.binding.Agent
	if sc.Agent == "" {
		return agentEditor{}, domain.ErrAgentVersion
	}
	e, err := lockEditor(ctx, n.q, sc)
	if err != nil {
		return e, err
	}
	valid := e.active.Scope == "roster" && n.binding.BindingType == "roster_agent" ||
		e.active.Scope == "workflow_only" && n.binding.BindingType == "inline_agent" &&
			e.active.OwnerApp == sc.App && e.active.Workflow == n.workflow.ID.String() && e.active.Node == n.node
	if !valid {
		return e, domain.ErrAgentVersion
	}
	return e, nil
}

func (n nodeEditor) version(ctx context.Context, id string) (sqlc.NodeEditorVersionRow, error) {
	if n.binding.Agent == "" || id == "" {
		return sqlc.NodeEditorVersionRow{}, domain.ErrAgentVersion
	}
	v, err := n.q.NodeEditorVersion(ctx, sqlc.NodeEditorVersionParams{Tenant: n.sc.Tenant, Agent: n.binding.Agent, Snapshot: id})
	return v, missing(err, domain.ErrAgentVersion)
}

func (n nodeEditor) newInline(ctx context.Context, m domain.AgentMetadata, config string, imported bool) (domain.AgentReference, error) {
	var ref domain.AgentReference
	if m.Name == "" {
		m.Name = "Workflow Agent " + n.node
	}
	if utf8.RuneCountInString(m.Name) > 255 {
		return ref, domain.ErrInvalid
	}
	sc, q := n.sc, n.q
	role := m.AgentRole()
	agent, err := q.CreateWorkflowAgent(ctx, sqlc.CreateWorkflowAgentParams{Imported: imported, Tenant: sc.Tenant, App: sc.App, Workflow: n.workflow.ID.String(), Node: &n.node,
		Name: m.Name, Description: m.Description, Role: &role, Icon: m.Icon, IconType: m.IconType, Background: m.IconBackground, Actor: sc.Account})
	if err != nil {
		return ref, err
	}
	sc.Agent = agent
	e, err := lockEditor(ctx, q, sc)
	if err != nil {
		return ref, err
	}
	head, err := q.AgentComposerHead(ctx, sqlc.AgentComposerHeadParams{Tenant: sc.Tenant, Agent: agent})
	if err != nil {
		return ref, err
	}
	if err = e.ensureRuntimeApp(ctx, head.IdentityDoc); err != nil {
		return ref, err
	}
	c, err := domain.StoredComposer(config)
	if err != nil {
		return ref, err
	}
	op := "create_version"
	if imported {
		op = "import_package"
	}
	v, err := e.writeVersion(ctx, versionWrite{Config: config, HasModel: c.Soul["model"] != nil, Operation: op})
	if err != nil {
		return ref, err
	}
	return domain.AgentReference{Kind: "inline_agent", Agent: agent, Snapshot: v.ID}, nil
}

func (n *nodeEditor) saveJob(ctx context.Context, c domain.AgentComposer, ref domain.AgentReference) error {
	g, err := domain.InspectGraph([]byte(n.workflow.Graph), true)
	if err != nil {
		return err
	}
	job, err := g.ApplyNodeJob(n.node, n.binding.NodeJobConfig, c, ref)
	if err != nil {
		return err
	}
	sc, q := n.sc, n.q
	if err = lockAddedAgentFiles(ctx, q, sc.Tenant, n.binding.NodeJobConfig, job); err != nil {
		return err
	}
	graph, err := g.GraphJSON()
	if err != nil {
		return err
	}
	wf := n.workflow.ID.String()
	if err = requireAgentWrite(q.PutDraftBinding(ctx, sqlc.PutDraftBindingParams{Tenant: sc.Tenant, App: sc.App, Workflow: wf, Account: sc.Account, Node: n.node, Kind: ref.Kind, Agent: ref.Agent, Snapshot: ref.Snapshot, Job: job})); err != nil {
		return err
	}
	if graph != n.workflow.Graph {
		if err = requireAgentWrite(q.SetDraftAgentGraph(ctx, sqlc.SetDraftAgentGraphParams{Tenant: sc.Tenant, App: sc.App, Workflow: wf, Graph: graph})); err != nil {
			return err
		}
		n.workflow.Graph = graph
	}
	n.binding, err = q.LockComposerBinding(ctx, sqlc.LockComposerBindingParams{Tenant: sc.Tenant, App: sc.App, Workflow: wf, Node: n.node})
	return err
}

// Preserve the editor's file overlay only while it still points to the
// selected snapshot. A rebased draft keeps its existing identity.
func (n nodeEditor) inlineSoul(ctx context.Context, e agentEditor) (domain.AgentComposer, sqlc.NodeEditorVersionRow, sqlc.EditorDraftRow, error) {
	var d sqlc.EditorDraftRow
	v, err := n.version(ctx, n.binding.Snapshot)
	if err != nil {
		return domain.AgentComposer{}, v, d, err
	}
	d, err = e.draft(ctx, "")
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return domain.AgentComposer{}, v, d, err
	}
	overlay := ""
	if d.Base == n.binding.Snapshot {
		overlay = d.ConfigSnapshot
	}
	c, err := domain.NodeComposerSoul(v.ConfigSnapshot, overlay)
	return c, v, d, err
}

func (n nodeEditor) updateInline(ctx context.Context, e agentEditor, previous sqlc.NodeEditorVersionRow, d sqlc.EditorDraftRow, config string, note *string) (string, error) {
	c, err := domain.StoredComposer(config)
	if err != nil {
		return "", err
	}
	v, err := e.writeVersion(ctx, versionWrite{Operation: "save_current_version", Note: note, Previous: n.binding.Snapshot, Before: previous.ConfigSnapshot,
		Config: config, Home: previous.Home, HasModel: c.Soul["model"] != nil})
	if err != nil {
		return "", err
	}
	if d.ID != "" {
		next := d
		next.Base, next.ConfigSnapshot, next.Home = v.ID, config, previous.Home
		if _, err = e.save(ctx, "", n.sc.Account, d, next); err != nil {
			return "", err
		}
	}
	return v.ID, nil
}

func (s *Store) SaveNodeJob(ctx context.Context, sc domain.Scope, node string, c domain.AgentComposer, visible domain.Filter) (domain.View, error) {
	op, err := c.Operation()
	if err != nil {
		return nil, err
	}
	if op != nil && !visible.SeesAgent(op.Target) {
		return nil, domain.ErrCallTarget
	}
	var out domain.View
	err = s.editNode(ctx, sc, node, func(n nodeEditor) error {
		if err := (agentEditor{q: n.q, sc: sc}).checkResources(ctx, c); err != nil {
			return err
		}
		if err := n.stageNodeJob(ctx, c, op, visible); err != nil {
			return err
		}
		state, err := n.read(ctx, "")
		if err != nil {
			return err
		}
		out = state.Saved(op)
		return nil
	})
	return out, err
}

func (n *nodeEditor) stageNodeJob(ctx context.Context, c domain.AgentComposer, op *domain.CandidateOperation, visible domain.Filter) error {
	b, sc := n.binding, n.sc
	inline := b.BindingType == "inline_agent"
	if op != nil && !inline {
		return domain.ComposerError("Configure Call agents on an inline or source Agent.")
	}
	ref := domain.AgentReference{Kind: b.BindingType, Agent: b.Agent, Snapshot: b.Snapshot}
	requested := c.NodeBinding()
	if b.BindingType == "roster_agent" && requested.Kind != "inline_agent" {
		// A node job is independent of its shared roster Agent configuration.
		return n.saveJob(ctx, c, ref)
	}
	if b.BindingType == "roster_agent" && (requested.Agent != "" || requested.Snapshot != "") {
		return domain.ComposerParameterError("Start from Scratch must not provide an existing inline agent binding.")
	}
	var e agentEditor
	var previous sqlc.NodeEditorVersionRow
	var draft sqlc.EditorDraftRow
	var current domain.AgentComposer
	var err error
	rev := sqlc.ReadComposerRevisionRow{Revision: "0"}
	if b.ID != "" {
		e, err = n.boundAgent(ctx)
		if err != nil {
			return err
		}
		scope := "agent:" + b.Agent
		if inline {
			scope = "workflow:" + b.ID
			sc.Agent = b.Agent
			replay, err := readReceipt(ctx, n.q, sc, scope, c.Expected(), op)
			if err != nil || replay {
				return err
			}
		}
		rev, err = n.q.ReadComposerRevision(ctx, sqlc.ReadComposerRevisionParams{Tenant: sc.Tenant, Scope: scope})
		if err != nil {
			return err
		}
		if err = c.CheckRevision(rev.Revision, rev.Managed, false); err != nil {
			return err
		}
	}
	if inline {
		current, previous, draft, err = n.inlineSoul(ctx, e)
	} else {
		current, err = domain.StoredComposer("{}")
	}
	if err != nil {
		return err
	}
	var change domain.AgentDraftChange
	if c.Soul != nil || op != nil {
		change, err = c.SharedChange(current, op)
		if err != nil {
			return err
		}
		if err = checkCallTargets(ctx, n.q, sc, change.Targets, visible); err != nil {
			return err
		}
	}
	if err = c.CheckRevision(rev.Revision, rev.Managed, change.Managed); err != nil {
		return err
	}
	if !inline {
		config := change.Config
		if config == "" {
			data, err := json.Marshal(current.Soul)
			if err != nil {
				return err
			}
			config = string(data)
		}
		ref, err = n.newInline(ctx, domain.AgentMetadata{}, config, false)
		if err != nil {
			return err
		}
	} else if op != nil && op.Applied || op == nil && c.Soul != nil {
		ref.Snapshot, err = n.updateInline(ctx, e, previous, draft, change.Config, c.VersionNote())
		if err != nil {
			return err
		}
	}
	if op == nil || op.Applied {
		job := c
		if op != nil {
			job = domain.AgentComposer{}
		}
		if err = n.saveJob(ctx, job, ref); err != nil {
			return err
		}
	}
	scope := "workflow:" + n.binding.ID
	revision, err := advanceComposer(ctx, n.q, sc.Tenant, scope, change.Managed)
	if err != nil {
		return err
	}
	return writeReceipt(ctx, n.q, sc, scope, c.Expected(), revision, op)
}
