package repo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func mcpDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (s *Store) RegisterMCPClient(ctx context.Context, client domain.MCPClient) error {
	uris, err := json.Marshal(client.Redirects)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.RegisterMCPClient(ctx, sqlc.RegisterMCPClientParams{ID: client.ID, ClientID: client.ClientID, Digest: mcpDigest(client.ClientID), Name: client.Name, Uris: uris, CreatedAt: pgtype.Timestamptz{Time: client.IssuedAt, Valid: true}}); err != nil {
			return err
		}
		return q.PurgeIdleMCPClients(ctx)
	})
}

// Both counters keep the release's fixed one-hour window. Repair a
// pre-existing key without a TTL without resetting its attempt count.
var countMCPRegistrations = redis.NewScript(`
local n=redis.call('INCR',KEYS[1])
local ttl=redis.call('TTL',KEYS[1])
if ttl<0 then redis.call('EXPIRE',KEYS[1],3600); ttl=3600 end
return {n,math.max(1,ttl)}
`)

func (s *Sessions) CountMCPRegistrations(ctx context.Context, ip string, global bool) (int, int, error) {
	key := "authorization_server:dcr-global"
	if !global {
		if ip == "" {
			ip = "unknown"
		}
		key = "authorization_server:dcr:" + ip
	}
	results, err := countMCPRegistrations.Run(ctx, s.client, []string{s.prefix + key}).Int64Slice()
	if err != nil {
		return 0, 0, err
	}
	return int(results[0]), int(results[1]), nil
}

func (s *Store) FindMCPClient(ctx context.Context, clientID string) (domain.MCPClient, error) {
	row, err := sqlc.New(s.pool).FindMCPClient(ctx, sqlc.FindMCPClientParams{ClientID: clientID, Digest: mcpDigest(clientID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.MCPClient{}, nil
	}
	if err != nil {
		return domain.MCPClient{}, err
	}
	c := domain.MCPClient{ID: row.ID, ClientID: row.ClientID, Name: row.Name, Kind: row.Kind, IssuedAt: row.CreatedAt.Time, FetchedAt: row.MetadataFetchedAt.Time}
	err = json.Unmarshal(row.RedirectUris, &c.Redirects)
	return c, err
}

func (s *Store) SaveMCPMetadata(ctx context.Context, c domain.MCPClient) (domain.MCPClient, error) {
	uris, err := json.Marshal(c.Redirects)
	if err != nil {
		return domain.MCPClient{}, err
	}
	row, err := sqlc.New(s.pool).SaveMCPMetadata(ctx, sqlc.SaveMCPMetadataParams{ID: uuid.NewString(), ClientID: c.ClientID, Digest: mcpDigest(c.ClientID), Name: c.Name, Uris: uris})
	if err != nil {
		return domain.MCPClient{}, err
	}
	c.ID, c.IssuedAt, c.FetchedAt = row.ID, row.CreatedAt.Time, row.MetadataFetchedAt.Time
	return c, nil
}
