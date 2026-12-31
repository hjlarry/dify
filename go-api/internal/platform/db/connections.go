// Package db opens shared PostgreSQL and Redis clients for API and worker.
package db

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/redis/go-redis/v9"
)

type Connections struct {
	Objects blob.Store
	Vault   *crypto.AzureKeyVault
	PG      *pgxpool.Pool
	Redis   *redis.Client
}

// OpenStorage binds API and worker credentials to the same backends.
// Database-only maintenance commands don't require storage credentials.
func (c *Connections) OpenStorage(ctx context.Context, cfg config.Config) error {
	var err error
	c.Vault, err = crypto.OpenKeyVault()
	if err != nil {
		return err
	}
	c.Objects, err = blob.Open(ctx, cfg.StoragePath)
	return err
}

func (c *Connections) CredentialKeys(cfg config.Config) crypto.CredentialKeys {
	return crypto.CredentialKeys{Root: cfg.StoragePath, Objects: c.Objects, Vault: c.Vault, Cache: c.Redis, Prefix: cfg.RedisPrefix}
}

// Stateless routes (version, health, and public configuration) are also
// available before storage is configured. Stateful routes fail closed.
func Open(ctx context.Context, cfg config.Config) (*Connections, error) {
	conn := &Connections{}
	if cfg.DatabaseURL == "" && cfg.RedisURL == "" {
		return conn, nil
	}
	if cfg.DatabaseURL == "" || cfg.RedisURL == "" || cfg.SecretKey == "" {
		return nil, errors.New("DATABASE_URL, REDIS_URL and SECRET_KEY are required together")
	}
	pg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return nil, errors.New("invalid DATABASE_URL")
	}
	pg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	cache, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		return nil, errors.New("invalid REDIS_URL")
	}
	conn.PG, err = pgxpool.NewWithConfig(ctx, pg)
	if err != nil {
		return nil, errors.New("cannot open PostgreSQL connection pool")
	}
	conn.Redis = redis.NewClient(cache)
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := conn.Ping(check); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// Ping checks both dependencies without exposing endpoint or credential details.
func (c *Connections) Ping(ctx context.Context) error {
	if c.PG == nil || c.PG.Ping(ctx) != nil {
		return errors.New("PostgreSQL unavailable")
	}
	if c.Redis == nil || c.Redis.Ping(ctx).Err() != nil {
		return errtext.New("Redis unavailable")
	}
	return nil
}

func (c *Connections) Close() {
	if store, ok := c.Objects.(io.Closer); ok {
		_ = store.Close()
	}
	if c.Redis != nil {
		_ = c.Redis.Close()
	}
	if c.PG != nil {
		c.PG.Close()
	}
}
