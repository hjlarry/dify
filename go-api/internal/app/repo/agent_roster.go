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

// The backing App and its first snapshot are private until publish. Version
// one is an editing baseline and has no publish-visible revision.
func (s *Store) CreateAgent(ctx context.Context, sc domain.Scope, m domain.AgentMetadata) (domain.Scope, error) {
	if err := m.Validate(); err != nil {
		return domain.Scope{}, err
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := createRosterAgent(ctx, q, &sc, m, nil); err != nil {
			return err
		}
		_, err := startDebugThread(ctx, q, sc, "debug_build")
		return err
	})
	if err != nil {
		return domain.Scope{}, err
	}
	s.created(ctx, sc.Tenant, sc.App, "agent")
	return sc, nil
}

func createRosterAgent(ctx context.Context, q *sqlc.Queries, created *domain.Scope, m domain.AgentMetadata, initial *domain.AgentComposer) error {
	sc := *created
	m.Mode = "agent"
	var err error
	sc.App, err = create(ctx, q, sc, m.Metadata, nil)
	if err != nil {
		return err
	}
	if err = linkModel(ctx, q, sc, nil); err != nil {
		return err
	}
	var config string
	var hasModel bool
	if initial == nil {
		llm, err := q.WorkspaceDefaultLLM(ctx, sc.Tenant)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		config, hasModel, err = domain.InitialAgentSoul(llm.ProviderName, llm.ModelName)
		if err != nil {
			return err
		}
	} else {
		data, err := json.Marshal(initial.Soul)
		if err != nil {
			return err
		}
		config, hasModel = string(data), initial.Soul["model"] != nil
		if err = lockAddedAgentFiles(ctx, q, sc.Tenant, "", config); err != nil {
			return err
		}
	}
	sc.Agent, err = q.InitRosterAgent(ctx, sqlc.InitRosterAgentParams{Tenant: sc.Tenant, App: sc.App, Role: m.AgentRole(), VersionID: uuid.NewString(), RevisionID: uuid.NewString(), Config: config, HasModel: hasModel})
	if err != nil {
		return agentWriteError(err)
	}
	*created = sc
	return nil
}

func startDebugThread(ctx context.Context, q *sqlc.Queries, sc domain.Scope, draftType string) (string, error) {
	id, err := q.StartAgentDebugThread(ctx, sqlc.StartAgentDebugThreadParams{DraftType: draftType, Tenant: sc.Tenant, App: sc.App, Agent: sc.Agent, Account: sc.Account})
	return id, missing(err, domain.ErrMissing)
}

// Lock the agent before checking its per-editor mapping. A soft-deleted
// debug conversation is replaced without changing other editors' threads.
func (s *Store) AgentBuild(ctx context.Context, sc domain.Scope) (domain.AgentBuild, error) {
	var b domain.AgentBuild
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		owner, err := q.LockAgentBuildOwner(ctx, sqlc.LockAgentBuildOwnerParams{Tenant: sc.Tenant, Agent: sc.Agent, App: sc.App})
		if err != nil {
			return missing(err, domain.ErrMissing)
		}
		b.AppID, b.Role, b.Ready = owner.AppID, owner.Role, owner.Ready
		return ensureBuildThread(ctx, q, sc, &b)
	})
	return b, err
}

func ensureBuildThread(ctx context.Context, q *sqlc.Queries, sc domain.Scope, b *domain.AgentBuild) error {
	thread, err := q.AgentDebugThread(ctx, sqlc.AgentDebugThreadParams{DraftType: "debug_build", Tenant: sc.Tenant, Agent: sc.Agent, Account: sc.Account, App: sc.App})
	if errors.Is(err, pgx.ErrNoRows) {
		b.Conversation, err = startDebugThread(ctx, q, sc, "debug_build")
		return err
	}
	b.Conversation, b.Messages = thread.Conversation, thread.Messages
	return err
}

func (s *Store) AgentRuntimeApplication(ctx context.Context, tenant, agent string) (string, error) {
	id, err := sqlc.New(s.Pool).AgentRuntimeApplication(ctx, sqlc.AgentRuntimeApplicationParams{Tenant: tenant, Agent: agent})
	return id, missing(err, domain.ErrAgentMissing)
}

func (s *Store) UpdateAgentFeatures(ctx context.Context, sc domain.Scope, features map[string]any) error {
	return s.editAgent(ctx, sc, func(e agentEditor) error {
		if err := e.resolveRuntime(ctx); err != nil {
			return err
		}
		return linkModel(ctx, e.q, e.sc, features)
	})
}

func freeRosterName(ctx context.Context, q *sqlc.Queries, tenant string, candidates []string) (string, error) {
	used, err := q.UsedAgentNames(ctx, sqlc.UsedAgentNamesParams{Tenant: tenant, Names: candidates})
	if err != nil {
		return "", err
	}
	busy := map[string]bool{}
	for _, name := range used {
		busy[name] = true
	}
	for _, name := range candidates {
		if !busy[name] {
			return name, nil
		}
	}
	return "", domain.ErrAgentNameConflict
}
