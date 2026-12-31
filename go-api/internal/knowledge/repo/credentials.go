package repo

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func sourceRows(ctx context.Context, q *sqlc.Queries, a domain.Scope, p domain.SourceProvider, id string, stored, first bool) ([]domain.SourceCredential, error) {
	if id != "" && uuid.Validate(id) != nil {
		return nil, domain.ErrSourceCredential
	}
	rows, err := q.SourceCredentials(ctx, sqlc.SourceCredentialsParams{Tenant: a.Tenant, Actor: a.Account, Plugin: p.Plugin, Provider: p.Name, Selected: id, Stored: stored, Preferred: first})
	if err != nil {
		return nil, err
	}
	out := make([]domain.SourceCredential, len(rows))
	for i, r := range rows {
		out[i] = domain.SourceCredential{ID: r.ID, Owner: r.Owner, AuthType: r.AuthType, Sealed: r.Sealed, Expires: int64(r.ExpiresAt), Name: r.Name, Visibility: r.Visibility, Avatar: r.AvatarUrl, Default: r.IsDefault, Updated: r.UpdatedAt.Time}
	}
	return out, nil
}

// A stored document's explicit ID must not fall back to the workspace default.
func (s *Store) SourceCredential(ctx context.Context, a domain.Scope, p domain.SourceProvider, id string, stored bool) (domain.SourceCredential, error) {
	rows, err := sourceRows(ctx, sqlc.New(s.Pool), a, p, id, stored, true)
	if err != nil {
		return domain.SourceCredential{}, err
	}
	if len(rows) == 0 {
		if id == "" && p.DefaultURL != "" {
			return domain.SourceCredential{}, nil
		}
		return domain.SourceCredential{}, domain.ErrSourceCredential
	}
	return rows[0], nil
}

func (s *Store) VisibleSources(ctx context.Context, a domain.Scope, p domain.SourceProvider) ([]domain.SourceCredential, error) {
	return sourceRows(ctx, sqlc.New(s.Pool), a, p, "", false, false)
}
func sourceName(kind, name string, used []string) (string, error) {
	if name != "" && !slices.Contains(used, name) {
		return name, nil
	}
	if name != "" && kind != "oauth2" {
		return "", domain.ErrSourceName
	}
	prefix := cmp.Or(name, "API KEY")
	if kind == "oauth2" && name == "" {
		prefix = "AUTH"
	}
	highest := 0
	for _, current := range used {
		suffix, ok := strings.CutPrefix(strings.TrimSpace(current), prefix)
		if !ok || len(suffix) == 0 || strings.TrimLeftFunc(suffix, unicode.IsSpace) == suffix {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimSpace(suffix)); err == nil {
			highest = max(highest, n)
		}
	}
	if highest == math.MaxInt {
		return "", domain.ErrSourceName
	}
	return fmt.Sprintf("%s %d", prefix, highest+1), nil
}

func (s *Store) EditSource(ctx context.Context, a domain.Scope, p domain.SourceProvider, e domain.SourceEdit) error {
	if a.Service() || a.Dataset != "" {
		return domain.ErrForbidden
	}
	v := e.Credential
	if utf8.RuneCountInString(v.Name) > 100 || strings.ContainsRune(v.Name, 0) || v.Expires > math.MaxInt32 || v.Expires < math.MinInt32 {
		return domain.Invalid("Invalid datasource credential.")
	}
	err := s.change(ctx, a, true, func(q *sqlc.Queries) error {
		if v.AuthType == "oauth2" && e.Action != "refresh" && a.Role != "" {
			role, err := q.KnowledgeJobActor(ctx, sqlc.KnowledgeJobActorParams{Tenant: a.Tenant, Actor: a.Account})
			if err != nil {
				return missing(err, domain.ErrForbidden)
			}
			if role != a.Role {
				return domain.ErrForbidden
			}
		}
		if e.Action == "create" {
			names, err := q.ExistingSourceNames(ctx, sqlc.ExistingSourceNamesParams{Tenant: a.Tenant, Provider: p.Name, Plugin: p.Plugin})
			if err != nil {
				return err
			}
			name, err := sourceName(v.AuthType, v.Name, names)
			if err != nil {
				return err
			}
			return q.CreateSourceCredential(ctx, sqlc.CreateSourceCredentialParams{ID: uuid.NewString(), Tenant: a.Tenant, Plugin: p.Plugin, Provider: p.Name, Kind: v.AuthType,
				Name: name, Owner: v.Owner, Visibility: v.Visibility, Avatar: cmp.Or(value(v.Avatar), "default"), Sealed: []byte(v.Sealed), Expires: int32(v.Expires)})
		}
		if uuid.Validate(v.ID) != nil {
			return domain.ErrSourceCredential
		}
		if _, err := q.LockSourceCredential(ctx, sqlc.LockSourceCredentialParams{ID: v.ID, Tenant: a.Tenant, Plugin: p.Plugin, Provider: p.Name}); err != nil {
			return missing(err, domain.ErrSourceCredential)
		}
		rows, err := sourceRows(ctx, q, a, p, v.ID, e.Action == "refresh" && e.Stored, true)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return domain.ErrSourceCredential
		}
		current := rows[0]
		if e.Expected != nil && !reflect.DeepEqual(current, *e.Expected) {
			return domain.ErrSourceChanged
		}
		switch e.Action {
		case "delete":
			return q.DeleteSourceCredential(ctx, sqlc.DeleteSourceCredentialParams{Tenant: a.Tenant, Provider: p.Name, Plugin: p.Plugin, ID: v.ID})
		case "default":
			if current.Visibility != "all_team_members" {
				return domain.Invalid("The workspace default credential must be shared with the entire team")
			}
			return q.DefaultSourceCredential(ctx, sqlc.DefaultSourceCredentialParams{Tenant: a.Tenant, Provider: p.Name, Plugin: p.Plugin, ID: v.ID})
		case "update", "update-name":
			if v.Sealed != "" && (current.AuthType != "api-key" || e.Expected == nil) {
				return domain.Invalid("Use reauthorization to update OAuth credentials")
			}
			current.Name = cmp.Or(v.Name, current.Name)
			current.Sealed = cmp.Or(v.Sealed, current.Sealed)
		case "reauthorize", "refresh":
			if current.AuthType != "oauth2" || v.Sealed == "" || e.Action == "refresh" && e.Expected == nil {
				return domain.ErrSourceCredential
			}
			current.Sealed, current.Expires = v.Sealed, v.Expires
			if value(v.Avatar) != "" {
				current.Avatar = v.Avatar
			}
		default:
			return domain.Invalid("Invalid credential operation.")
		}
		return q.UpdateSourceCredential(ctx, sqlc.UpdateSourceCredentialParams{Tenant: a.Tenant, Provider: p.Name, Plugin: p.Plugin, ID: v.ID, Name: current.Name, Sealed: []byte(current.Sealed), Expires: int32(current.Expires), Avatar: current.Avatar})
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return domain.ErrSourceName
	}
	return err
}

func readSourceClient(ctx context.Context, q *sqlc.Queries, tenant string, p domain.SourceProvider) (domain.SourceClient, error) {
	r, err := q.SourceClient(ctx, sqlc.SourceClientParams{Tenant: tenant, Plugin: p.Plugin, Provider: p.Name})
	return domain.SourceClient{Sealed: r.Sealed, System: r.SystemParams, Enabled: r.Enabled}, err
}
func (s *Store) SourceClient(ctx context.Context, tenant string, p domain.SourceProvider) (domain.SourceClient, error) {
	return readSourceClient(ctx, sqlc.New(s.Pool), tenant, p)
}
func (s *Store) SetSourceClient(ctx context.Context, a domain.Scope, p domain.SourceProvider, before, next domain.SourceClient) error {
	if a.Service() || a.Dataset != "" {
		return domain.ErrForbidden
	}
	return s.change(ctx, a, true, func(q *sqlc.Queries) error {
		current, err := readSourceClient(ctx, q, a.Tenant, p)
		if err != nil {
			return err
		}
		if current.Sealed != before.Sealed || current.Enabled != before.Enabled {
			return domain.ErrSourceChanged
		}
		if next.Sealed == "" {
			return q.RemoveSourceClient(ctx, sqlc.RemoveSourceClientParams{Tenant: a.Tenant, Plugin: p.Plugin, Provider: p.Name})
		}
		n, err := q.SaveSourceClient(ctx, sqlc.SaveSourceClientParams{ID: uuid.NewString(), Tenant: a.Tenant, Plugin: p.Plugin, Provider: p.Name, Sealed: []byte(next.Sealed),
			Enabled: next.Enabled, Previous: before.Sealed, WasEnabled: before.Enabled})
		if err == nil && n != 1 {
			return domain.ErrSourceChanged
		}
		return err
	})
}

func (s *Store) WorkspaceSourceMetadata(ctx context.Context, tenant string, p domain.SourceProvider) ([]domain.SourceCredential, error) {
	rows, err := sqlc.New(s.Pool).WorkspaceSourceMetadata(ctx, sqlc.WorkspaceSourceMetadataParams{Tenant: tenant, Plugin: p.Plugin, Provider: p.Name})
	if err != nil {
		return nil, err
	}
	out := make([]domain.SourceCredential, len(rows))
	for i, r := range rows {
		out[i] = domain.SourceCredential{ID: r.ID, Name: r.Name, AuthType: r.AuthType, Default: r.Preferred}
	}
	return out, nil
}

// ReplaceSystemSourceClient preserves the release's JSONB system credentials.
// The install-wide row is separate from every workspace's encrypted override.
func (s *Store) ReplaceSystemSourceClient(ctx context.Context, p domain.SourceProvider, params map[string]any) (string, error) {
	if p.Plugin == "" || p.Name == "" || params == nil {
		return "", domain.Invalid("Invalid datasource client.")
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return "", err
	}
	var id string
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.RemoveSystemDatasourceClient(ctx, sqlc.RemoveSystemDatasourceClientParams{PluginID: p.Plugin, Provider: p.Name}); err != nil {
			return err
		}
		var err error
		id, err = q.InsertSystemDatasourceClient(ctx, sqlc.InsertSystemDatasourceClientParams{PluginID: p.Plugin, Provider: p.Name, Params: raw})
		return err
	})
	if err != nil {
		return "", err
	}
	return id, nil
}
