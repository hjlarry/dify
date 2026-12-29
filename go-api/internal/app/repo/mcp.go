package repo

import (
	"context"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func serverRecord(row sqlc.AppMcpServer) domain.MCPServer {
	params := json.RawMessage(row.Parameters)
	if !json.Valid(params) {
		params, _ = json.Marshal(row.Parameters)
	}
	return domain.MCPServer{ID: row.ID.String(), Name: row.Name, Code: row.ServerCode, Description: row.Description, Parameters: params,
		Status: row.Status, Created: row.CreatedAt.Time.Unix(), Updated: row.UpdatedAt.Time.Unix()}
}

func (s *Store) MCPServer(ctx context.Context, scope domain.Scope) (*domain.MCPServer, error) {
	q := sqlc.New(s.Pool)
	if _, err := q.ConsoleAppMode(ctx, sqlc.ConsoleAppModeParams{Tenant: scope.Tenant, App: scope.App}); err != nil {
		return nil, missing(err, domain.ErrConsoleApp)
	}
	row, err := q.ConsoleMCPServer(ctx, sqlc.ConsoleMCPServerParams{Tenant: scope.Tenant, App: scope.App})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	result := serverRecord(row)
	return &result, nil
}

func (s *Store) SaveMCP(ctx context.Context, scope domain.Scope, in domain.ServerUpdate) (domain.MCPServer, error) {
	if in.Parameters == nil || utf8.RuneCountInString(in.Description) > 255 || in.ID != "" && uuid.Validate(in.ID) != nil {
		return domain.MCPServer{}, domain.ErrInvalid
	}
	switch in.Status {
	case "", "active", "inactive", "normal":
	default:
		return domain.MCPServer{}, domain.ErrInvalid
	}
	raw, err := json.Marshal(in.Parameters)
	if err != nil {
		return domain.MCPServer{}, domain.ErrInvalid
	}
	return s.changeMCP(ctx, scope, func(q *sqlc.Queries) (sqlc.AppMcpServer, error) {
		if in.ID == "" {
			secret, err := code(16)
			if err != nil {
				return sqlc.AppMcpServer{}, err
			}
			row, err := q.CreateAppMCP(ctx, sqlc.CreateAppMCPParams{Tenant: scope.Tenant, App: scope.App, Description: in.Description, Parameters: string(raw), ServerCode: secret})
			return row, missing(err, domain.ErrServerConflict)
		}
		return q.UpdateAppMCP(ctx, sqlc.UpdateAppMCPParams{Tenant: scope.Tenant, App: scope.App, Server: in.ID, Description: in.Description, Parameters: string(raw), Status: in.Status})
	})
}

func (s *Store) RefreshMCP(ctx context.Context, scope domain.Scope) (domain.MCPServer, error) {
	return s.changeMCP(ctx, scope, func(q *sqlc.Queries) (sqlc.AppMcpServer, error) {
		secret, err := code(16)
		if err != nil {
			return sqlc.AppMcpServer{}, err
		}
		return q.RotateAppMCP(ctx, sqlc.RotateAppMCPParams{Tenant: scope.Tenant, App: scope.App, ServerCode: secret})
	})
}

func (s *Store) changeMCP(ctx context.Context, scope domain.Scope, change func(*sqlc.Queries) (sqlc.AppMcpServer, error)) (domain.MCPServer, error) {
	var result domain.MCPServer
	for {
		err := s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
			if app.Status != "normal" {
				return domain.ErrConsoleApp
			}
			row, err := change(q)
			if err != nil {
				return missing(err, domain.ErrServerMissing)
			}
			result = serverRecord(row)
			return nil
		})
		if errors.Is(err, domain.ErrMissing) {
			err = domain.ErrConsoleApp
		}
		var dbErr *pgconn.PgError
		if errors.As(err, &dbErr) && dbErr.Code == "23505" && dbErr.ConstraintName == "unique_app_mcp_server_server_code" {
			continue
		}
		return result, err
	}
}

func (s *Store) ResolveMCP(ctx context.Context, code string) (domain.MCPIdentity, error) {
	var id domain.MCPIdentity
	if s.Pool == nil || code == "" || utf8.RuneCountInString(code) > 255 {
		return id, domain.ErrServerMissing
	}
	row, err := sqlc.New(s.Pool).ResolveMCPCode(ctx, code)
	if err != nil {
		return id, missing(err, domain.ErrServerMissing)
	}
	return domain.MCPIdentity{Code: code, Tenant: row.Tenant, App: row.App, Server: row.Server}, nil
}

// Repeat the complete lookup after parsing so rotation, deactivation or
// replacement during a slow request cannot change the resolved identity.
func (s *Store) MCPPublication(ctx context.Context, id domain.MCPIdentity) (domain.Publication, error) {
	row, err := sqlc.New(s.Pool).MCPPublication(ctx, sqlc.MCPPublicationParams{Code: id.Code, Server: id.Server, Tenant: id.Tenant, App: id.App})
	if err != nil {
		return domain.Publication{}, missing(err, domain.ErrServerMissing)
	}
	return domain.Publication{MCPIdentity: id, Mode: row.Mode, Name: row.Name, Description: row.Description, Parameters: row.Parameters,
		Workflow: row.Workflow, Graph: row.Graph, ModelConfig: row.ModelConfig, Form: row.Form}, nil
}
