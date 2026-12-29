package repo

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
	workflow "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Store) Bindings(ctx context.Context, sc domain.Scope, agent string) (domain.Bindings, error) {
	out := domain.Bindings{Agent: agent, IDs: []string{}, Data: []domain.Binding{}}
	rows, err := sqlc.New(s.Pool).BoundSkills(ctx, sqlc.BoundSkillsParams{Tenant: sc.Tenant, Agent: agent})
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		var b domain.Binding
		if err = json.Unmarshal(row.Item, &b); err != nil {
			return out, err
		}
		if row.Manifest != nil {
			if err = s.publishedIdentity(ctx, sc.Tenant, row.ArchiveID, *row.Manifest, &b); err != nil {
				return out, err
			}
		}
		out.Data = append(out.Data, b)
		out.IDs = append(out.IDs, b.ID)
	}
	return out, nil
}

func checkSelection(ctx context.Context, q *sqlc.Queries, tenant, agent string, ids []string) error {
	rows, err := q.SelectedSkills(ctx, sqlc.SelectedSkillsParams{Tenant: tenant, Agent: agent, Ids: ids})
	if err != nil {
		return err
	}
	if len(rows) != len(ids) {
		return &domain.Failure{Status: 404, Code: "skill_not_found", Message: "one or more skills were not found"}
	}
	selected := make(map[string]bool, len(rows))
	for _, row := range rows {
		if !row.Bound {
			selected[row.Name] = true
		}
	}
	if len(selected) == 0 {
		return nil
	}
	raw, err := q.AgentSkillConfig(ctx, sqlc.AgentSkillConfigParams{Tenant: tenant, Agent: agent})
	if err != nil {
		return err
	}
	var config struct {
		Skills []workflow.AgentAsset `json:"config_skills"`
	}
	if err = json.Unmarshal([]byte(raw), &config); err != nil {
		return err
	}
	var conflicts []string
	for _, a := range config.Skills {
		if !a.Missing && selected[a.Name] {
			conflicts = append(conflicts, a.Name)
			delete(selected, a.Name)
		}
	}
	if len(conflicts) != 0 {
		sort.Strings(conflicts)
		e := domain.Fail("agent_skill_name_conflict", "agent already has a config skill with the same name")
		e.Details = map[string]any{"names": conflicts}
		return e
	}
	return nil
}

// Serialize replacement on the agent, then hold the selected skill rows in
// ID order through commit so a concurrent confirmed deletion cannot orphan a binding.
func (s *Store) ReplaceBindings(ctx context.Context, sc domain.Scope, agent string, ids []string) (domain.Bindings, error) {
	out := domain.Bindings{Agent: agent, IDs: ids, Data: []domain.Binding{}}
	if ids == nil {
		out.IDs = []string{}
	}
	if err := domain.CheckBindings(ids); err != nil {
		return out, err
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		_, err := q.MarkAgentSkillDraft(ctx, sqlc.MarkAgentSkillDraftParams{Tenant: sc.Tenant, Agent: agent, Account: sc.Account})
		if errors.Is(err, pgx.ErrNoRows) {
			return &domain.Failure{Status: 404, Code: "agent_not_found", Message: "agent not found"}
		}
		if err != nil {
			return err
		}
		if len(ids) > 0 {
			if err = checkSelection(ctx, q, sc.Tenant, agent, ids); err != nil {
				return err
			}
		}
		if err = q.ClearAgentSkills(ctx, sqlc.ClearAgentSkillsParams{Tenant: sc.Tenant, Agent: agent}); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		return q.AddAgentSkills(ctx, sqlc.AddAgentSkillsParams{Tenant: sc.Tenant, Agent: agent, Account: sc.Account, Ids: ids})
	})
	return out, err
}

func (s *Store) References(ctx context.Context, sc domain.Scope, id string) ([]domain.Reference, error) {
	q := sqlc.New(s.Pool)
	if _, err := info(ctx, q, sc.Tenant, id); err != nil {
		return nil, err
	}
	rows, err := q.SkillReferences(ctx, sqlc.SkillReferencesParams{Tenant: sc.Tenant, Skill: id})
	if err != nil {
		return nil, err
	}
	agents := make([]domain.Reference, 0, len(rows))
	var nodes []domain.Reference
	for _, row := range rows {
		agent := domain.Reference{Type: "agent", AgentID: row.AgentID, Icon: row.Icon, IconType: row.IconType, Background: row.IconBackground, Name: row.Name, Display: row.Name}
		node := agent
		if err = json.Unmarshal(row.Node, &node); err != nil {
			return nil, err
		}
		if node.NodeID != nil && node.WorkflowName != nil {
			node.Type = "workflow_agent_node"
			if node.Name == "" {
				node.Name = *node.NodeID
			}
			node.NodeName = &node.Name
			node.Display = node.Name + " (" + *node.WorkflowName + ")"
			nodes = append(nodes, node)
			if row.InlineAgent {
				continue
			}
		}
		agents = append(agents, agent)
	}
	sort.SliceStable(agents, func(i, j int) bool { return agents[i].Display < agents[j].Display })
	sort.SliceStable(nodes, func(i, j int) bool { return nodes[i].Display < nodes[j].Display })
	return append(agents, nodes...), nil
}

func (s *Store) publishedIdentity(ctx context.Context, tenant, id, manifest string, b *domain.Binding) error {
	var m domain.Manifest
	if json.Unmarshal([]byte(manifest), &m) == nil && m.Name != "" {
		b.Name, b.Display, b.Description = m.Name, domain.DisplayName(m.Name, m.Display), m.Description
		return nil
	}
	data, err := s.content(ctx, tenant, id, true)
	if err != nil {
		var missing *domain.Failure
		if errors.As(err, &missing) {
			return nil
		}
		return err
	}
	b.ReadLegacy(data, s.Limits)
	return nil
}

func (s *Store) RuntimeSkills(ctx context.Context, sel workflow.SkillSelection) ([]workflow.AgentAsset, error) {
	rows, err := sqlc.New(s.Pool).RuntimeAgentSkills(ctx, sqlc.RuntimeAgentSkillsParams{Tenant: sel.Tenant, Agent: sel.Agent, Draft: sel.Draft, Snapshot: sel.Snapshot})
	if err != nil {
		return nil, err
	}
	assets := make([]workflow.AgentAsset, 0, len(rows))
	for _, row := range rows {
		b := domain.Binding{Name: row.Name, Display: row.DisplayName, Description: row.Description}
		if err = s.publishedIdentity(ctx, sel.Tenant, row.ArchiveID, row.Manifest, &b); err != nil {
			return nil, err
		}
		media := "application/zip"
		assets = append(assets, workflow.AgentAsset{WorkspaceSkillID: row.SkillID, DisplayName: b.Display, Name: b.Name, Description: b.Description, Kind: "tool_file", ID: row.ArchiveID, Media: &media, Size: &row.ArchiveSize, Hash: &row.HashCode})
	}
	return assets, nil
}
