package repo

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// A repeatable read keeps the exported app, site, model and requested workflow
// consistent even when the editor publishes a new version during the export.
func readExportApp(ctx context.Context, q *sqlc.Queries, scope domain.Scope, mode string) (sqlc.ReadAppsRow, error) {
	rows, err := q.ReadApps(ctx, sqlc.ReadAppsParams{App: scope.App, Tenant: scope.Tenant, Account: scope.Account, Mode: mode, Detail: true, Unrestricted: true, PageLimit: 1})
	if err != nil {
		return sqlc.ReadAppsRow{}, err
	}
	if len(rows) != 1 || rows[0].ID != scope.App {
		return sqlc.ReadAppsRow{}, domain.ErrMissing
	}
	return rows[0], nil
}

func exportAppMetadata(a sqlc.ReadAppsRow) domain.Metadata {
	return domain.Metadata{Mode: a.Mode, Name: a.Name, Description: a.Description, IconType: a.IconType, Icon: a.Icon, IconBackground: a.IconBackground, AnswerIcon: a.UseIconAsAnswerIcon}
}

func (s *Store) Export(ctx context.Context, scope domain.Scope, version string, secrets bool) (domain.Document, error) {
	return s.export(ctx, scope, version, secrets, nil, false)
}

func (s *Store) CopyDocument(ctx context.Context, sc domain.Scope) (domain.Document, error) {
	return s.export(ctx, sc, "", true, nil, true)
}
func (s *Store) ReadAppPackage(ctx context.Context, scope domain.Scope, version string, secrets bool) (domain.AppPackageSource, error) {
	var src domain.AppPackageSource
	doc, err := s.export(ctx, scope, version, secrets, &src, false)
	if err != nil {
		return domain.AppPackageSource{}, err
	}
	src.Document = doc
	return src, nil
}

func (s *Store) export(ctx context.Context, scope domain.Scope, version string, secrets bool, resources *domain.AppPackageSource, copyRoster bool) (domain.Document, error) {
	doc := domain.Document{PreserveRoster: copyRoster}
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		a, err := readExportApp(ctx, q, scope, "all")
		if err != nil {
			return err
		}
		doc.App = exportAppMetadata(a)
		site, err := record(a.Site)
		if err != nil {
			return err
		}
		doc.Site = domain.SiteDocument(site)
		if resources != nil {
			icons := domain.AgentExportSource{App: doc.App, Site: doc.Site}
			if err = loadPackageFiles(ctx, q, scope.Tenant, &icons); err != nil {
				return err
			}
			resources.Icons = icons.Uploads
		}
		if !workflowApp(a.Mode) {
			doc.Model, err = modelConfig(a.ModelConfig, true)
			if err == nil && doc.Model == nil {
				return domain.Invalid("Missing app configuration, please check.")
			}
			return err
		}
		selection := "draft"
		if version != "" {
			if uuid.Validate(version) != nil {
				return domain.ErrNoVersion
			}
			selection = version
		}
		records, err := q.WorkflowRecords(ctx, sqlc.WorkflowRecordsParams{App: scope.App, Tenant: scope.Tenant, Selection: selection, PageSize: 1})
		if err != nil {
			return err
		}
		if len(records) == 0 {
			if version != "" {
				return domain.ErrNoVersion
			}
			return domain.ErrNoDraft
		}
		w := records[0].Workflow
		if version != "" && w.Version == "draft" {
			return domain.ErrNoVersion
		}
		doc.Workflow, err = s.workflowDocument(ctx, q, scope, w, secrets)
		if err != nil {
			return err
		}
		return readWorkflowAgents(ctx, q, scope, w, &doc, resources)
	})
	if err != nil {
		return domain.Document{}, err
	}
	return doc, nil
}

func (s *Store) workflowDocument(ctx context.Context, q *sqlc.Queries, scope domain.Scope, w sqlc.Workflow, secrets bool) (*domain.WorkflowDocument, error) {
	wd := &domain.WorkflowDocument{Pipeline: []any{}, Features: map[string]any{}}
	if err := decodeObject(w.Graph, &wd.Graph); err != nil {
		return nil, err
	}
	if w.Features != "" {
		if err := decodeObject(w.Features, &wd.Features); err != nil {
			return nil, err
		}
	}
	var err error
	wd.Conversation, err = domain.ParseVariables(w.ConversationVariables)
	if err != nil {
		return nil, err
	}
	wd.Environment, err = s.readEnvironment(ctx, q, scope, w.EnvironmentVariables, secrets)
	if err != nil {
		return nil, err
	}
	return wd, nil
}

func (s *Store) readEnvironment(ctx context.Context, q *sqlc.Queries, scope domain.Scope, raw string, secrets bool) (domain.Variables, error) {
	env, err := domain.ParseVariables(raw)
	if err != nil {
		return nil, err
	}
	var key *rsa.PrivateKey
	for i, v := range env {
		if v.Type != "secret" {
			continue
		}
		env[i].Value = ""
		if !secrets {
			continue
		}
		if key == nil {
			public, err := q.TenantPublicKey(ctx, scope.Tenant)
			if err != nil {
				return nil, err
			}
			key, err = (crypto.CredentialKeys{Root: s.StoragePath, Objects: s.Objects}).Load(ctx, scope.Tenant, false, public)
			if err != nil {
				return nil, err
			}
		}
		ciphertext, ok := v.Value.(string)
		if !ok {
			return nil, domain.Invalid("Invalid environment variable.")
		}
		if ciphertext != "" {
			env[i].Value, err = crypto.DecryptToken(ciphertext, key)
			if err != nil {
				return nil, err
			}
		}
	}
	return env, nil
}

func decodeObject(raw string, obj *map[string]any) error {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(obj)
}

func (s *Store) Import(ctx context.Context, scope domain.Scope, doc domain.Document, expected *string) (string, string, []domain.View, error) {
	if expected != nil && scope.App == "" {
		return "", "", nil, domain.ErrImportStale
	}
	isNew := scope.App == ""
	mode := doc.App.Mode
	nodes, err := doc.PrepareWorkflowPackages()
	if err != nil {
		return "", "", nil, err
	}
	var imported *workflowImport
	if nodes != nil {
		imported = &workflowImport{nodes: nodes, local: map[string]localizedPackage{}}
	}
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := s.registerPackageFiles(ctx, q, scope, doc.Files); err != nil {
			return err
		}
		var old sqlc.Workflow
		m := doc.App
		if err := checkIcon(ctx, q, scope.Tenant, m.IconType, m.Icon); err != nil {
			if !errors.Is(err, domain.ErrIcon) {
				return err
			}
			m.FallbackIcon()
		}
		if scope.App == "" {
			var err error
			scope.App, err = create(ctx, q, scope, m, doc.Model)
			if err != nil {
				return err
			}
		} else {
			a, err := q.LockApp(ctx, sqlc.LockAppParams{App: scope.App, Tenant: scope.Tenant})
			if err != nil {
				return missing(err, domain.ErrMissing)
			}
			mode = a.Mode
			old, err = draftForUpdate(ctx, q, scope)
			if err != nil {
				return err
			}
			if expected != nil {
				if !old.ID.Valid {
					return domain.ErrImportStale
				}
				current, err := s.workflowDocument(ctx, q, scope, old, false)
				if err != nil {
					return err
				}
				if err := current.RequireDraft(expected); err != nil {
					return err
				}
			}
			if err := doc.Workflow.Overwrite(mode); err != nil {
				return err
			}
			if err := q.UpdateApp(ctx, sqlc.UpdateAppParams{Account: scope.Account, Tenant: scope.Tenant, App: scope.App, Name: &m.Name, Description: &m.Description, Icon: m.Icon, IconType: m.IconType, IconBackground: m.IconBackground, UpdateIcon: true}); err != nil {
				return err
			}
		}
		if len(doc.Site) > 0 {
			if err := importSite(ctx, q, scope, m, doc.Site); err != nil {
				return err
			}
		}
		if !workflowApp(mode) {
			return nil
		}
		if doc.Workflow == nil {
			return domain.ErrNoDraft
		}
		draft, err := doc.Workflow.Draft()
		if err != nil {
			return err
		}
		if _, err := saveDraft(ctx, q, scope, mode, old, draft, imported); err != nil {
			return err
		}
		return q.ClearAppDraftVariables(ctx, sqlc.ClearAppDraftVariablesParams{Tenant: scope.Tenant, App: scope.App})
	})
	if err != nil {
		return "", "", nil, err
	}
	var warnings []domain.View
	if imported != nil {
		warnings = imported.warnings
	}
	if isNew {
		s.created(ctx, scope.Tenant, scope.App, mode)
	}
	return scope.App, mode, warnings, nil
}

func importSite(ctx context.Context, q *sqlc.Queries, s domain.Scope, m domain.Metadata, site map[string]any) error {
	kind, _ := site["icon_type"].(string)
	icon, _ := site["icon"].(string)
	if kind == "image" || kind == "" && icon != "" {
		// The site can inherit the previous icon type on an overwrite. Never let
		// a naked upload ID implicitly refer to a file owned by another tenant.
		if kind == "image" || uuid.Validate(icon) == nil {
			image := "image"
			if err := checkIcon(ctx, q, s.Tenant, &image, &icon); err != nil {
				if !errors.Is(err, domain.ErrIcon) {
					return err
				}
				site["icon_type"], site["icon"], site["icon_background"] = m.IconType, m.Icon, m.IconBackground
			}
		}
	}
	payload, err := json.Marshal(site)
	if err != nil {
		return err
	}
	n, err := q.ImportSite(ctx, sqlc.ImportSiteParams{Tenant: s.Tenant, App: s.App, Account: s.Account, Config: payload})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.Invalid("App Site is unavailable")
	}
	return nil
}
