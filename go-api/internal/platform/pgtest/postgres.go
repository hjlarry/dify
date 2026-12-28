// Package pgtest runs integration tests on a private PostgreSQL socket.
// It never accepts a database DSN or applies the test schema to an existing cluster.
package pgtest

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func binaries(t testing.TB) string {
	t.Helper()
	if path, err := exec.LookPath("postgres"); err == nil {
		return filepath.Dir(path)
	}
	// The same protocol can be exercised on laptops without a system Postgres.
	out, err := exec.CommandContext(t.Context(), "uv", "run", "--no-project", "--python", "3.12", "--with", "pgserver==0.1.4",
		"python", "-c", "import pathlib, pgserver; print(pathlib.Path(pgserver.__file__).parent / 'pginstall/bin')").Output()
	if err != nil {
		t.Fatalf("put PostgreSQL server tools on PATH or provide uv with pgserver: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func Open(t testing.TB) *pgxpool.Pool {
	t.Helper()
	bin := binaries(t)
	dir, err := os.MkdirTemp("/tmp", "dify-go-pg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	data := filepath.Join(dir, "data")
	run := func(ctx context.Context, tool string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, filepath.Join(bin, tool), args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s failed: %s %v", tool, out, err)
		}
	}
	ctx := t.Context()
	run(ctx, "initdb", "-D", data, "-U", "postgres", "--no-locale", "-E", "UTF8", "--auth-local=trust", "--auth-host=reject", "--no-sync")
	t.Cleanup(func() {
		if _, err := os.Stat(filepath.Join(data, "postmaster.pid")); err == nil {
			deadline, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			run(deadline, "pg_ctl", "-D", data, "-m", "immediate", "-w", "stop")
		}
	})
	run(ctx, "pg_ctl", "-D", data, "-l", filepath.Join(dir, "postgres.log"), "-o", "-F -h '' -k "+dir+" -p 5432 -c timezone=UTC", "-w", "start")
	pool, err := pgxpool.New(ctx, "host="+dir+" user=postgres dbname=postgres port=5432 sslmode=disable pool_max_conns=8")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var actual string
	if err := pool.QueryRow(ctx, "SHOW data_directory").Scan(&actual); err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(data)
	if actual != data && actual != real {
		t.Fatal("refusing to load fixtures outside disposable cluster")
	}
	_, source, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(source), "../../..")
	schema, err := os.ReadFile(filepath.Join(root, "spec/schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	// Use the pinned migration on servers predating PostgreSQL 18, as in check_schema.sh.
	var version int
	if err := pool.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version < 180000 {
		files, err := filepath.Glob(filepath.Join(root, "../api/migrations/versions/*-1c9ba48be8e4_*.py"))
		if err != nil || len(files) != 1 {
			t.Fatal("uuidv7 migration unavailable")
		}
		raw, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		start, end := bytes.Index(raw, []byte("DO $do$")), bytes.Index(raw, []byte("$do$;"))
		if start < 0 || end < start {
			t.Fatal("missing UUID migration")
		}
		if _, err := pool.Exec(ctx, string(raw[start:end+5])); err != nil {
			t.Fatal(err)
		}
	}
	var extension bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_available_extensions WHERE name='uuid-ossp')").Scan(&extension); err != nil {
		t.Fatal(err)
	}
	if !extension {
		schema = bytes.Replace(schema, []byte(`CREATE EXTENSION IF NOT EXISTS "uuid-ossp";`),
			[]byte("CREATE FUNCTION uuid_generate_v4() RETURNS uuid LANGUAGE SQL VOLATILE AS 'SELECT gen_random_uuid()';"), 1)
	}
	Exec(t, pool, string(schema))
	legacy, err := os.ReadFile(filepath.Join(root, "internal/repo/sqlc/legacy.sql"))
	if err != nil {
		t.Fatal(err)
	}
	Exec(t, pool, string(legacy))
	migrations, err := filepath.Glob(filepath.Join(root, "migrations", "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range migrations {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		Exec(t, pool, string(b))
	}
	return pool
}

func Exec(t testing.TB, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}
