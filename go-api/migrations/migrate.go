// Package migrations installs an empty database or adds the Go worker tables
// to a migrated Dify 1.21.1 database. It never imports the test/sqlc schema.
package migrations

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

const (
	Install         = "install"
	Upgrade         = "upgrade"
	Check           = "check"
	Coexist         = "coexist"
	CheckCoexist    = "check-coexist"
	adoption        = "002_resume_knowledge.sql"
	pendingAdoption = adoption + ".deferred"
	revision        = "2c85aed4013a"
)

//go:embed 1.21.1.ddl [0-9]*.sql
var scripts embed.FS

//go:embed coexist_schema.sql
var coexistSchemaSQL string

// ForDeployment leaves outstanding indexing work with the original workers
// until the operator explicitly upgrades after the coexistence window.
func ForDeployment(mode string, dual bool) string {
	if dual {
		switch mode {
		case Upgrade:
			return Coexist
		case Check:
			return CheckCoexist
		}
	}
	return mode
}

// ApplyURL runs a standalone schema command without starting application services.
func ApplyURL(ctx context.Context, dsn, mode string) error {
	if dsn == "" {
		return errors.New("DATABASE_URL is required")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return errors.New("invalid DATABASE_URL")
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return errors.New("PostgreSQL unavailable")
	}
	return Apply(ctx, pool, mode)
}

// Apply serializes installation and upgrade attempts. Schema changes, job
// adoption and the migration ledger commit together or roll back together.
func Apply(ctx context.Context, pool *pgxpool.Pool, mode string) error {
	switch mode {
	case Install, Upgrade, Coexist, Check, CheckCoexist:
	default:
		return errors.New("mode must be install, upgrade, coexist, check or check-coexist")
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL search_path TO pg_catalog, public;
 SET LOCAL timezone TO 'UTC';
 SELECT pg_advisory_xact_lock(hashtextextended('dify-go-migrations',0))`); err != nil {
			return err
		}
		var baseline, ledger bool
		if err := tx.QueryRow(ctx, `SELECT to_regclass('public.alembic_version') IS NOT NULL, to_regclass('public.go_schema_migrations') IS NOT NULL`).Scan(&baseline, &ledger); err != nil {
			return err
		}
		if !baseline {
			if mode != Install || ledger {
				return errors.New("missing 1.21.1 schema, install only on an empty database")
			}
			if err := install(ctx, tx); err != nil {
				return err
			}
		} else if mode == Install && !ledger {
			return errors.New("existing installation requires an explicit upgrade after stopping the old workers")
		}
		dual := mode == Coexist || mode == CheckCoexist
		if pin := os.Getenv("GO_COEXIST_SCHEMA_SHA256"); dual && pin != "" {
			var actual string
			if err := tx.QueryRow(ctx, coexistSchemaSQL).Scan(&actual); err != nil {
				return fmt.Errorf("check manually managed Python schema: %w", err)
			}
			if actual != pin {
				return errors.New("Python schema or Alembic revision differs from GO_COEXIST_SCHEMA_SHA256")
			}
		} else {
			var expected bool
			if err := tx.QueryRow(ctx, `SELECT count(*)=1 AND min(version_num)=$1 FROM public.alembic_version`, revision).Scan(&expected); err != nil {
				return err
			}
			if !expected {
				return fmt.Errorf("expected Dify 1.21.1 Alembic head %s", revision)
			}
		}
		if dual {
			// Both schema variants carry the same Alembic head. A fresh
			// The original Go baseline omitted setup and External Agent tables.
			// Never add missing Python tables behind a reviewed coexistence pin.
			var full bool
			if err := tx.QueryRow(ctx, `SELECT to_regclass('public.human_input_contact_identities') IS NOT NULL
 AND to_regclass('public.external_agent_heads') IS NOT NULL`).Scan(&full); err != nil {
				return err
			}
			if !full {
				return errors.New("coexistence requires the complete Python 1.21.1 schema, not the standalone Go installation")
			}
		}
		if !ledger {
			if mode == Check || mode == CheckCoexist {
				return errtext.New("Go migrations have not been applied")
			}
			if _, err := tx.Exec(ctx, `CREATE TABLE public.go_schema_migrations(
     name text PRIMARY KEY, checksum bytea NOT NULL, applied_at timestamptz NOT NULL DEFAULT now()
   )`); err != nil {
				return err
			}
		}
		return applyScripts(ctx, tx, mode)
	})
}

func install(ctx context.Context, tx pgx.Tx) error {
	var nonempty, uuid bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (
 SELECT FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='public' AND c.relkind IN ('r','p','v','m','S','f')
 ), to_regprocedure('public.uuid_generate_v4()') IS NOT NULL`).Scan(&nonempty, &uuid); err != nil {
		return err
	}
	if nonempty {
		return errors.New("refusing to install into a nonempty public schema")
	}
	if !uuid {
		if _, err := tx.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS "uuid-ossp" WITH SCHEMA public`); err != nil {
			return fmt.Errorf("install uuid-ossp: %w", err)
		}
	}
	data, err := scripts.ReadFile("1.21.1.ddl")
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, string(data)); err != nil {
		return fmt.Errorf("create Dify 1.21.1: %w", err)
	}
	return nil
}

type entry struct {
	Name     string
	Checksum []byte
}

func applyScripts(ctx context.Context, tx pgx.Tx, mode string) error {
	names, err := fs.Glob(scripts, "[0-9]*.sql")
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, "SELECT name,checksum FROM public.go_schema_migrations ORDER BY name")
	if err != nil {
		return err
	}
	applied, err := pgx.CollectRows(rows, pgx.RowToStructByPos[entry])
	if err != nil {
		return err
	}
	if len(applied) > len(names) {
		return errors.New("database has newer Go migrations than this binary")
	}
	for i, name := range names {
		data, err := scripts.ReadFile(name)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(data)
		if i < len(applied) {
			record := applied[i]
			deferred := name == adoption && record.Name == pendingAdoption
			if (record.Name != name && !deferred) || !bytes.Equal(digest[:], record.Checksum) {
				return fmt.Errorf("database migration history differs at %s", name)
			}
			if !deferred || mode == Coexist || mode == CheckCoexist {
				continue
			}
			if mode != Upgrade {
				return errors.New("document adoption deferred during coexistence; drain classic workers before upgrade")
			}
			if _, err = tx.Exec(ctx, "DELETE FROM public.go_schema_migrations WHERE name=$1", pendingAdoption); err != nil {
				return err
			}
		}
		if mode == Check || mode == CheckCoexist {
			return fmt.Errorf("pending migration %s", name)
		}
		if mode == Coexist && name == adoption {
			// Pin the script's checksum without claiming that it has run.
			name = pendingAdoption
		} else if _, err = tx.Exec(ctx, string(data)); err != nil {
			return fmt.Errorf("apply %s: %w", name, err)
		}
		if _, err = tx.Exec(ctx, "INSERT INTO public.go_schema_migrations(name,checksum) VALUES ($1,$2)", name, digest[:]); err != nil {
			return err
		}
	}
	return nil
}
