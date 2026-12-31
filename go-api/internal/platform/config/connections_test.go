package config

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

func TestDeploymentConnections(t *testing.T) {
	for _, key := range strings.Fields("DATABASE_URL REDIS_URL DB_HOST DB_PORT DB_USERNAME DB_PASSWORD DB_DATABASE DB_TYPE DB_EXTRAS DB_CHARSET REDIS_HOST REDIS_PORT REDIS_USERNAME REDIS_PASSWORD REDIS_DB REDIS_USE_SSL REDIS_USE_CLUSTERS REDIS_USE_SENTINEL") {
		t.Setenv(key, "")
	}
	cfg, err := DeploymentFromEnv()
	if err != nil || cfg.DatabaseURL != "" || cfg.RedisURL != "" {
		t.Fatal("missing hosts should preserve stateless mode")
	}
	t.Setenv("DB_HOST", "db_postgres")
	t.Setenv("REDIS_HOST", "redis")
	cfg, err = DeploymentFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	pg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil || pg.ConnConfig.Host != "db_postgres" || pg.ConnConfig.Database != "dify" || pg.ConnConfig.User != "postgres" || pg.ConnConfig.Port != 5432 {
		t.Fatal("default PostgreSQL settings")
	}
	r, err := redis.ParseURL(cfg.RedisURL)
	if err != nil || r.Addr != "redis:6379" || r.DB != 0 || r.TLSConfig != nil {
		t.Fatal("default Redis settings")
	}
	const secret = "local:/+@?# &=百分"
	for key, value := range map[string]string{
		"DB_USERNAME": "test+user", "DB_PASSWORD": secret, "DB_DATABASE": "app+name", "DB_PORT": "7543",
		"DB_EXTRAS": "sslmode=disable&application_name=hello%20world", "DB_CHARSET": "UTF8",
		"REDIS_HOST": "::1", "REDIS_PORT": "6380", "REDIS_USERNAME": "dify+cache", "REDIS_PASSWORD": secret, "REDIS_DB": "5", "REDIS_USE_SSL": "true",
	} {
		t.Setenv(key, value)
	}
	cfg, err = DeploymentFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	dsn, err := DatabaseURLFromEnv()
	if err != nil || dsn != cfg.DatabaseURL {
		t.Fatal("migration must use the same database")
	}
	pg, err = pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid generated data source")
	}
	c := pg.ConnConfig
	if c.User != "test+user" || c.Password != secret || c.Port != 7543 || c.Database != "app+name" || c.RuntimeParams["application_name"] != "hello world" || c.RuntimeParams["client_encoding"] != "UTF8" {
		t.Fatal("lost a PostgreSQL field")
	}
	r, err = redis.ParseURL(cfg.RedisURL)
	if err != nil || r.Addr != "[::1]:6380" || r.Username != "dify+cache" || r.Password != secret || r.DB != 5 || r.TLSConfig == nil || r.TLSConfig.InsecureSkipVerify {
		t.Fatal("lost a Redis field")
	}
	for key, value := range map[string]string{"DB_TYPE": "mysql", "DB_PORT": "0", "DB_EXTRAS": "x=%GG", "DB_HOST": "a/b", "REDIS_HOST": "user@redis", "REDIS_PORT": "65536", "REDIS_DB": "-1", "REDIS_USE_SSL": "maybe", "REDIS_USE_CLUSTERS": "true", "REDIS_USE_SENTINEL": "true"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, value)
			if _, err := DeploymentFromEnv(); err == nil || strings.Contains(err.Error(), secret) {
				t.Fatal("invalid split settings must return a redacted error")
			}
			t.Setenv("DATABASE_URL", "postgresql://preferred/db")
			t.Setenv("REDIS_URL", "redis://preferred/1")
			cfg, err := DeploymentFromEnv()
			if err != nil || cfg.DatabaseURL != "postgresql://preferred/db" || cfg.RedisURL != "redis://preferred/1" {
				t.Fatal("explicit URLs should win")
			}
		})
	}
}
