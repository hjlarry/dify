package repo

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func importIDs(ids map[string]bool) []string {
	var valid []string
	for id := range ids {
		if parsed, err := uuid.Parse(id); err == nil {
			valid = append(valid, parsed.String())
		}
	}
	return valid
}

func localAgentReferences(ctx context.Context, q *sqlc.Queries, sc domain.Scope, p domain.AgentPackage) (domain.AgentImportFacts, error) {
	refs := p.References()
	if len(refs.ToolFiles)+len(refs.Uploads)+len(refs.Datasets) == 0 {
		return refs, nil
	}
	rows, err := q.AgentImportReferences(ctx, sqlc.AgentImportReferencesParams{
		Tenant: sc.Tenant, Actor: sc.Account, Tools: importIDs(refs.ToolFiles), Uploads: importIDs(refs.Uploads), Datasets: importIDs(refs.Datasets),
	})
	clear(refs.ToolFiles)
	clear(refs.Uploads)
	clear(refs.Datasets)
	for _, r := range rows {
		switch r.Kind {
		case "tool_file":
			refs.ToolFiles[r.ID] = true
		case "upload_file":
			refs.Uploads[r.ID] = true
		case "dataset":
			refs.Datasets[r.ID] = true
		}
	}
	return refs, err
}

func importAgentSkills(ctx context.Context, q *sqlc.Queries, sc domain.Scope, version string, skills []domain.PackageSkill) ([]domain.View, error) {
	if len(skills) == 0 {
		return nil, nil
	}
	skills = slices.Clone(skills)
	slices.SortStableFunc(skills, func(a, b domain.PackageSkill) int { return cmp.Compare(a.Priority, b.Priority) })
	raw, err := json.Marshal(skills)
	if err != nil {
		return nil, err
	}
	names, err := q.RestoreAgentImportSkills(ctx, sqlc.RestoreAgentImportSkillsParams{Agent: sc.Agent, Snapshot: version, Tenant: sc.Tenant, Actor: sc.Account, Bindings: raw})
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	for _, name := range names {
		found[name] = true
	}
	var warnings []domain.View
	for _, item := range skills {
		if !found[item.Name] {
			warnings = append(warnings, domain.WorkspaceSkillWarning(item.Name))
		}
	}
	return warnings, nil
}

// ImportAgent creates an unpublished app, the first revision and its shared
// draft atomically. There is no live version or public endpoint at import.
func (s *Store) ImportAgent(ctx context.Context, sc domain.Scope, in domain.AgentImport) (domain.Scope, []domain.View, error) {
	var warnings []domain.View
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := s.registerPackageFiles(ctx, q, sc, in.Files); err != nil {
			return err
		}
		name, err := freeRosterName(ctx, q, sc.Tenant, domain.AgentImportNames(in.Agent.Name))
		if err != nil {
			return err
		}
		if in.Archive {
			in.App.Name = name
		}
		if err = checkIcon(ctx, q, sc.Tenant, in.App.IconType, in.App.Icon); err != nil {
			if in.RequireIcon || !errors.Is(err, domain.ErrIcon) {
				return err
			}
			in.App.FallbackIcon()
		}
		sc.App, err = create(ctx, q, sc, in.App, nil)
		if err != nil {
			return err
		}
		if err = linkModel(ctx, q, sc, nil); err != nil {
			return err
		}
		if len(in.Site) > 0 {
			if err = importSite(ctx, q, sc, in.App, in.Site); err != nil {
				return err
			}
		}
		facts, err := localAgentReferences(ctx, q, sc, in.Package)
		if err != nil {
			return err
		}
		config, issues, err := in.Package.Resolve("agent", facts)
		if err != nil {
			return err
		}
		warnings = issues
		version := uuid.NewString()
		args := sqlc.InitRosterAgentParams{Tenant: sc.Tenant, App: sc.App, Role: in.Agent.AgentRole(), Imported: true, RosterName: name,
			VersionID: version, RevisionID: uuid.NewString(), Config: config, HasModel: in.Package.Soul["model"] != nil}
		if in.Archive {
			err = checkIcon(ctx, q, sc.Tenant, in.Agent.IconType, in.Agent.Icon)
			if err == nil {
				args.RosterIconType, args.RosterIcon, args.RosterBackground = in.Agent.IconType, in.Agent.Icon, in.Agent.IconBackground
			} else if in.RequireIcon || !errors.Is(err, domain.ErrIcon) {
				return err
			}
		}
		sc.Agent, err = q.InitRosterAgent(ctx, args)
		if err != nil {
			return agentWriteError(err)
		}
		if err = requireAgentWrite(q.WriteEditorDraft(ctx, sqlc.WriteEditorDraftParams{
			Tenant: sc.Tenant, Agent: sc.Agent, Draft: uuid.NewString(), Base: version, Actor: sc.Account, Config: config,
		})); err != nil {
			return err
		}
		missing, err := importAgentSkills(ctx, q, sc, version, in.Package.WorkspaceSkills)
		warnings = append(warnings, missing...)
		return err
	})
	if err != nil {
		return domain.Scope{}, nil, err
	}
	s.created(ctx, sc.Tenant, sc.App, "agent")
	return sc, warnings, nil
}
