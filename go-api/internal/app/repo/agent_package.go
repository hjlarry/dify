package repo

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	skill "github.com/langgenius/dify/go-api/internal/skill/domain"
)

func (s *Store) RosterAgentForApp(ctx context.Context, sc domain.Scope) (string, error) {
	id, err := sqlc.New(s.Pool).RosterDebugAgent(ctx, sqlc.RosterDebugAgentParams{Tenant: sc.Tenant, App: sc.App})
	return id, missing(err, domain.ErrAgentMissing)
}

// ReadAgentPackage rechecks the authorized App/Agent pair and freezes all selected
// storage keys in a single read snapshot. Blob I/O starts after the tx closes.
func (s *Store) ReadAgentPackage(ctx context.Context, sc domain.Scope, version string, archive bool) (domain.AgentExportSource, error) {
	var src domain.AgentExportSource
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		app, err := readExportApp(ctx, q, sc, "agent")
		if err != nil {
			return err
		}
		src.App = exportAppMetadata(app)
		site, err := record(app.Site)
		if err != nil {
			return err
		}
		src.Site = domain.SiteDocument(site)
		owner, err := q.AgentPackageOwner(ctx, sqlc.AgentPackageOwnerParams{Tenant: sc.Tenant, App: sc.App, Agent: sc.Agent, Latest: version == ""})
		if err != nil {
			return missing(err, domain.ErrAgentMissing)
		}
		src.Metadata = domain.AgentMetadata{Metadata: domain.Metadata{Name: owner.Name, Description: owner.Description, IconType: owner.IconType, Icon: owner.Icon, IconBackground: owner.IconBackground}, Role: owner.Role}
		if version != "" {
			rows, err := q.VisibleAgentVersions(ctx, sqlc.VisibleAgentVersionsParams{Tenant: sc.Tenant, Agent: sc.Agent, VersionID: version})
			if err != nil {
				return err
			}
			if len(rows) != 1 {
				return domain.ErrAgentVersion
			}
			src.Soul = rows[0].Config
		} else {
			version = owner.ActiveID
			src.Soul = owner.Config
		}
		if src.Soul == "" {
			return domain.ErrAgentVersion
		}
		return loadAgentResources(ctx, q, sc, version, owner.HasDraft, archive, &src)
	})
	if err != nil {
		return domain.AgentExportSource{}, err
	}
	return src, nil
}

func loadAgentResources(ctx context.Context, q *sqlc.Queries, sc domain.Scope, version string, draft, archive bool, src *domain.AgentExportSource) error {
	if !archive {
		rows, err := q.AgentYAMLSkills(ctx, sqlc.AgentYAMLSkillsParams{Tenant: sc.Tenant, Agent: sc.Agent, Draft: draft, Snapshot: version})
		if err != nil {
			return err
		}
		for _, r := range rows {
			src.WorkspaceSkills = append(src.WorkspaceSkills, domain.PackageSkill{Name: r.Name, DisplayName: r.DisplayName, Description: r.Description, Priority: int(r.Priority)})
		}
		return nil
	}
	rows, err := q.RuntimeAgentSkills(ctx, sqlc.RuntimeAgentSkillsParams{Tenant: sc.Tenant, Agent: sc.Agent, Draft: draft, Snapshot: version})
	if err != nil {
		return err
	}
	for _, r := range rows {
		b := skill.Binding{Name: r.Name, Display: r.DisplayName, Description: r.Description}
		legacy := !b.ReadManifest(r.Manifest)
		src.WorkspaceSkills = append(src.WorkspaceSkills, domain.PackageSkill{Name: b.Name, DisplayName: b.Display, Description: b.Description, Priority: int(r.Priority), Key: r.FileKey, Legacy: legacy})
	}
	return loadPackageFiles(ctx, q, sc.Tenant, src)
}

func loadPackageFiles(ctx context.Context, q *sqlc.Queries, tenant string, src *domain.AgentExportSource) error {
	type file struct {
		ID      string `json:"file_id"`
		Kind    string `json:"file_kind"`
		Missing bool   `json:"is_missing"`
	}
	var refs struct {
		Files  []file `json:"config_files"`
		Skills []file `json:"config_skills"`
	}
	if src.Soul != "" && json.Unmarshal([]byte(src.Soul), &refs) != nil {
		return domain.ErrInvalid
	}
	args := sqlc.AgentPackageFilesParams{Tenant: tenant}
	for _, r := range append(refs.Files, refs.Skills...) {
		if r.Missing || uuid.Validate(r.ID) != nil {
			continue
		}
		if r.Kind == "upload_file" {
			args.Uploads = append(args.Uploads, r.ID)
		} else {
			args.Tools = append(args.Tools, r.ID)
		}
	}
	for _, m := range []domain.Metadata{src.App, src.Metadata.Metadata} {
		if m.IconType != nil && *m.IconType == "image" && m.Icon != nil && uuid.Validate(*m.Icon) == nil {
			args.Uploads = append(args.Uploads, *m.Icon)
		}
	}
	if id, ok := src.Site["icon"].(string); ok && src.Site["icon_type"] == "image" && uuid.Validate(id) == nil {
		args.Uploads = append(args.Uploads, id)
	}
	if len(args.Uploads)+len(args.Tools) == 0 {
		return nil
	}
	rows, err := q.AgentPackageFiles(ctx, args)
	if err != nil {
		return err
	}
	src.Uploads = map[string]domain.AgentPackageFile{}
	src.ToolFiles = map[string]domain.AgentPackageFile{}
	for _, r := range rows {
		target := src.Uploads
		if r.Tool {
			target = src.ToolFiles
		}
		target[r.ID] = domain.AgentPackageFile{Key: r.StorageKey, MIME: r.Mime, Extension: r.Extension}
	}
	return nil
}
