// Package pgtest runs integration tests on a private PostgreSQL socket.
// It never accepts a database DSN or applies the test schema to an existing cluster.
package pgtest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/migrations"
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

// Empty starts PostgreSQL without a Dify schema or external listener.
func Empty(t testing.TB) *pgxpool.Pool {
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
	// The embedded test server is distributed without extension packages.
	var available bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_available_extensions WHERE name='uuid-ossp')").Scan(&available); err != nil {
		t.Fatal(err)
	}
	if !available {
		Exec(t, pool, "CREATE FUNCTION public.uuid_generate_v4() RETURNS uuid LANGUAGE SQL VOLATILE AS 'SELECT gen_random_uuid()'")
	}
	return pool
}

func Open(t testing.TB) *pgxpool.Pool {
	t.Helper()
	pool := Empty(t)
	if err := migrations.Apply(t.Context(), pool, migrations.Install); err != nil {
		t.Fatal(err)
	}
	return pool
}

func Exec(t testing.TB, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}
