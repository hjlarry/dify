package repo

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type AgentSessions struct {
	Pool  *pgxpool.Pool
	Child *domain.CallPermit
}

func (a AgentSessions) BindAgent(ctx context.Context, scope domain.AgentScope, allocated *domain.AgentProvision) (domain.AgentSession, domain.AgentTarget, error) {
	o := scope.Owner
	if scope.DraftKind != "" && (o.Mode != "agent" || o.Role != "account" || scope.Temporary || a.Child != nil || scope.DraftKind != "draft" && scope.DraftKind != "build_draft") {
		return domain.AgentSession{}, domain.AgentTarget{}, domain.ErrAgentBinding
	}
	if o.Mode == "agent" {
		if !o.ToolOwner(scope.Message) || o.Valid() || scope.Node != "" || scope.Execution != "" || scope.ToolInvocation != "" || uuid.Validate(scope.Task) != nil || uuid.Validate(scope.AppAgent) != nil || uuid.Validate(scope.AppVersion) != nil {
			return domain.AgentSession{}, domain.AgentTarget{}, domain.ErrAgentBinding
		}
	} else if o.Tenant == "" || o.App == "" || o.Workflow == "" || o.User == "" || scope.Node == "" || uuid.Validate(scope.Execution) != nil || o.Role != "account" && o.Role != "end-user" {
		return domain.AgentSession{}, domain.AgentTarget{}, domain.ErrAgentBinding
	}
	tx, err := a.Pool.Begin(ctx)
	if err != nil {
		return domain.AgentSession{}, domain.AgentTarget{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s, target, err := a.bindAgent(ctx, sqlc.New(tx), scope, allocated)
	if errors.Is(err, pgx.ErrNoRows) {
		err = domain.ErrAgentBinding
	}
	if err != nil {
		return domain.AgentSession{}, domain.AgentTarget{}, err
	}
	if s.Participant == "" {
		return domain.AgentSession{}, target, nil
	}
	if err = tx.Commit(ctx); err != nil {
		return domain.AgentSession{}, domain.AgentTarget{}, errors.Join(domain.ErrAgentCommit, err)
	}
	return s, target, nil
}

func (a AgentSessions) bindAgent(ctx context.Context, q *sqlc.Queries, scope domain.AgentScope, allocated *domain.AgentProvision) (s domain.AgentSession, target domain.AgentTarget, err error) {
	o := scope.Owner
	var caller sqlc.WorkflowAgentCallerRow
	var draft *sqlc.LockDebugAgentGenerationRow
	if scope.DraftKind != "" {
		row, e := q.LockDebugAgentGeneration(ctx, sqlc.LockDebugAgentGenerationParams{Tenant: o.Tenant, App: o.App, Actor: o.User, Agent: scope.AppAgent, Snapshot: scope.AppVersion, Conversation: o.Conversation, VersionKind: scope.DraftKind})
		if e != nil {
			return s, target, e
		}
		draft = &row
	}
	if scope.Temporary {
		if a.Child == nil {
			return s, target, domain.ErrAgentBinding
		}
		caller, err = temporaryCaller(ctx, q, *a.Child, scope)
	} else if a.Child != nil {
		caller, err = childCaller(ctx, q, *a.Child, scope, allocated != nil)
	} else {
		caller, err = agentCaller(ctx, q, scope, draft)
	}
	if err != nil {
		return s, target, err
	}
	s = domain.AgentSession{Scope: scope, Binding: caller.BindingID, Agent: caller.AgentID, SnapshotID: caller.SnapshotID, Job: caller.NodeJobConfig}
	owner := scope.Workspace(s.Binding)
	w, err := q.AgentSessionWorkspace(ctx, sqlc.AgentSessionWorkspaceParams{Tenant: o.Tenant, App: o.App, OwnerKind: owner.OwnerType, OwnerID: owner.OwnerID, ScopeKey: owner.Key})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return s, target, err
	}
	if w.WorkspaceID != "" && w.BackendWorkspaceRef == "" {
		return s, target, domain.ErrAgentBinding
	}
	if err := loadParticipant(ctx, q, &s, w, caller.ParticipantID, draft); err != nil {
		return s, target, err
	}
	if scope.Temporary && s.Participant != "" && allocated != nil {
		return s, target, domain.ErrAgentConflict
	}
	if o.Mode == "agent" && s.SnapshotID != scope.AppVersion {
		return s, target, domain.ErrAgentConflict
	}
	var metadata map[string]any
	if o.Mode != "agent" {
		if json.Unmarshal([]byte(caller.ProcessData), &metadata) != nil || metadata == nil {
			return s, target, domain.ErrAgentBinding
		}
		for k, v := range s.Process() {
			if prev, ok := metadata[k]; ok && prev != v {
				return s, target, domain.ErrAgentBinding
			}
		}
		if metadata["workflow_tool_invocation_id"] != nil && scope.ToolInvocation == "" {
			return s, target, domain.ErrAgentBinding
		}
		if caller.ParticipantID != "" {
			if metadata["workflow_agent_binding_id"] != s.Binding {
				return s, target, domain.ErrAgentBinding
			}
			return s, target, nil
		}
	} else if caller.ParticipantID != "" {
		return s, target, nil
	}
	if s.Participant == "" {
		target = domain.AgentTarget{Binding: s.Binding, Agent: s.Agent, Snapshot: s.SnapshotID, Home: s.Home, Workspace: w.WorkspaceID, Existing: w.BackendWorkspaceRef, Job: s.Job, Config: s.Config}
		if s.Home != "" {
			target.HomeRef, err = q.AgentSessionHome(ctx, sqlc.AgentSessionHomeParams{Tenant: o.Tenant, Agent: s.Agent, Home: s.Home})
			if err != nil {
				return s, target, err
			}
			if target.HomeRef == "" {
				return s, target, domain.ErrAgentBinding
			}
		}
		if allocated == nil {
			return s, target, nil
		}
		if allocated.Target != target {
			return s, target, domain.ErrAgentConflict
		}
		if err := createAgentParticipant(ctx, q, &s, *allocated); err != nil {
			return s, target, err
		}
	}
	if scope.Temporary {
		return s, target, nil
	}
	if o.Mode == "agent" {
		var n int64
		if scope.DraftKind == "build_draft" {
			n, err = q.AttachAgentBuild(ctx, sqlc.AttachAgentBuildParams{Participant: s.Participant, Tenant: o.Tenant, Agent: s.Agent, Draft: s.SnapshotID, Actor: o.User})
		} else {
			n, err = q.AttachConversationAgent(ctx, sqlc.AttachConversationAgentParams{Participant: s.Participant, App: o.App, Conversation: o.Conversation})
		}
		if err == nil && n != 1 {
			err = domain.ErrAgentConflict
		}
		return s, target, err
	}
	maps.Copy(metadata, s.Process())
	data, err := json.Marshal(metadata)
	if err != nil {
		return s, target, err
	}
	n, err := q.AttachAgentSession(ctx, sqlc.AttachAgentSessionParams{Participant: s.Participant, Metadata: string(data), Tenant: o.Tenant, App: o.App, Workflow: o.Workflow, Execution: scope.Execution})
	if err == nil && n != 1 {
		err = domain.ErrAgentConflict
	}
	return s, target, err
}

// loadParticipant pins the original config generation even when the active
// roster version has since changed. A tool allocates per node execution.
func loadParticipant(ctx context.Context, q *sqlc.Queries, s *domain.AgentSession, w sqlc.AgentSessionWorkspaceRow, participant string, draft *sqlc.LockDebugAgentGenerationRow) error {
	scope := s.Scope
	o := scope.Owner
	s.Workspace = w.WorkspaceID
	if w.WorkspaceID != "" && (scope.Temporary || participant != "" || o.Mode != "agent" && scope.ToolInvocation == "" && (o.Conversation != "" || o.Run != "")) {
		participants, err := q.AgentSessionParticipants(ctx, sqlc.AgentSessionParticipantsParams{Tenant: o.Tenant, App: o.App, Agent: s.Agent, Workspace: w.WorkspaceID, Participant: participant})
		if err != nil {
			return err
		}
		if len(participants) > 1 {
			return domain.ErrAgentBinding
		}
		if len(participants) == 1 {
			p := participants[0]
			if p.AgentConfigVersionKind != scope.VersionKind() || p.BackendBindingRef == "" {
				return domain.ErrAgentBinding
			}
			s.Participant, s.BackendRef, s.SnapshotID, s.Home, s.Previous = p.ParticipantID, p.BackendBindingRef, p.SnapshotID, p.HomeID, p.State
			if p.State != "" {
				dec := json.NewDecoder(strings.NewReader(p.State))
				dec.UseNumber()
				if !json.Valid([]byte(p.State)) || dec.Decode(&s.Snapshot) != nil || s.Snapshot == nil {
					return domain.ErrAgentBinding
				}
			}
		}
	}
	if participant != "" && s.Participant != participant || s.SnapshotID == "" {
		return domain.ErrAgentBinding
	}
	if scope.Temporary {
		if s.Home != "" || w.WorkspaceID != "" && s.Participant == "" {
			return domain.ErrAgentBinding
		}
		return nil
	}
	var config sqlc.AgentSessionConfigRow
	if draft != nil {
		config.ConfigSnapshot, config.EncryptedCli, config.HomeID = draft.ConfigSnapshot, draft.EncryptedCli, draft.HomeID
	} else {
		var err error
		config, err = q.AgentSessionConfig(ctx, sqlc.AgentSessionConfigParams{Tenant: o.Tenant, Agent: s.Agent, Snapshot: s.SnapshotID})
		if err != nil {
			return err
		}
	}
	if s.Participant != "" && s.Home != config.HomeID {
		return domain.ErrAgentBinding
	}
	s.Home, s.Config, s.EncryptedCLI = config.HomeID, config.ConfigSnapshot, config.EncryptedCli
	return nil
}

func createAgentParticipant(ctx context.Context, q *sqlc.Queries, s *domain.AgentSession, p domain.AgentProvision) error {
	req, res := p.Request, p.Allocation
	o := s.Scope.Owner
	if req.Agent != s.Agent || req.Tenant != o.Tenant || req.HomeRef != p.Target.HomeRef || req.Existing != p.Target.Existing || res.BindingRef == "" || res.WorkspaceRef == "" {
		return domain.ErrAgentBinding
	}
	if s.Workspace == "" {
		owner := s.Scope.Workspace(s.Binding)
		n, err := q.CreateAgentSessionWorkspace(ctx, sqlc.CreateAgentSessionWorkspaceParams{Workspace: req.Workspace, Tenant: o.Tenant, App: o.App, OwnerKind: owner.OwnerType, OwnerID: owner.OwnerID, ScopeKey: owner.Key, BackendRef: res.WorkspaceRef})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrAgentConflict
		}
		s.Workspace = req.Workspace
	} else if req.Workspace != s.Workspace || res.WorkspaceRef != req.Existing {
		return domain.ErrAgentConflict
	}
	_, err := q.CreateAgentSessionBinding(ctx, sqlc.CreateAgentSessionBindingParams{VersionKind: s.Scope.VersionKind(), Participant: req.Binding, Tenant: o.Tenant, App: o.App, Workspace: s.Workspace, Agent: s.Agent, Home: s.Home, Snapshot: s.SnapshotID, BackendRef: res.BindingRef})
	if err != nil {
		return err
	}
	s.Participant, s.BackendRef = req.Binding, res.BindingRef
	return nil
}

func (a AgentSessions) Save(ctx context.Context, s domain.AgentSession, snapshot map[string]any) (domain.AgentSession, error) {
	if s.Scope.Temporary || a.Child != nil {
		return s, domain.ErrAgentBinding
	}
	if snapshot == nil {
		return s, nil
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return s, err
	}
	o := s.Scope.Owner
	owner := s.Scope.Workspace(s.Binding)
	q := sqlc.New(a.Pool)
	var n int64
	if o.Mode == "agent" {
		n, err = q.SaveConversationAgent(ctx, sqlc.SaveConversationAgentParams{VersionKind: s.Scope.VersionKind(), State: string(data), Participant: s.Participant, Tenant: o.Tenant, App: o.App, Agent: s.Agent, Snapshot: s.SnapshotID, BindingRef: s.BackendRef, Previous: s.Previous, Conversation: o.Conversation, ActorRole: o.Role, Actor: o.User, MessageID: s.Scope.Message, Task: s.Scope.Task})
	} else {
		n, err = q.SaveAgentSession(ctx, sqlc.SaveAgentSessionParams{State: string(data), Participant: s.Participant, Tenant: o.Tenant, App: o.App, Agent: s.Agent, Snapshot: s.SnapshotID, Previous: s.Previous, OwnerKind: owner.OwnerType, OwnerID: owner.OwnerID, ScopeKey: owner.Key, Execution: s.Scope.Execution, Node: s.Scope.Node, Workflow: o.Workflow})
	}
	if err != nil {
		return s, err
	}
	if n != 1 {
		return s, domain.ErrAgentConflict
	}
	s.Previous, s.Snapshot = string(data), snapshot
	return s, nil
}

func agentCaller(ctx context.Context, q *sqlc.Queries, scope domain.AgentScope, draft *sqlc.LockDebugAgentGenerationRow) (sqlc.WorkflowAgentCallerRow, error) {
	o := scope.Owner
	if o.Mode != "agent" {
		return q.WorkflowAgentCaller(ctx, sqlc.WorkflowAgentCallerParams{Tenant: o.Tenant, App: o.App, Workflow: o.Workflow, Node: scope.Node, Execution: scope.Execution, RunID: o.Run, UserRole: o.Role, UserID: o.User})
	}
	var caller sqlc.WorkflowAgentCallerRow
	participant, err := q.LockConversationAgent(ctx, sqlc.LockConversationAgentParams{Debugger: draft != nil, Tenant: o.Tenant, App: o.App, ActorRole: o.Role, Actor: o.User, Conversation: o.Conversation, MessageID: scope.Message, Task: scope.Task})
	if err != nil {
		return caller, err
	}
	if draft != nil {
		if scope.DraftKind == "build_draft" {
			participant = draft.BuildBinding
		}
		caller.AgentID, caller.SnapshotID, caller.ParticipantID = scope.AppAgent, scope.AppVersion, participant
		return caller, nil
	}
	v, err := q.PublishedConversationAgent(ctx, sqlc.PublishedConversationAgentParams{Tenant: o.Tenant, App: o.App, Conversation: o.Conversation, Participant: participant})
	if err != nil {
		return caller, err
	}
	if v.AgentID != scope.AppAgent || v.SnapshotID != scope.AppVersion {
		return caller, domain.ErrAgentConflict
	}
	caller.AgentID, caller.SnapshotID, caller.ParticipantID = v.AgentID, v.SnapshotID, participant
	return caller, nil
}
