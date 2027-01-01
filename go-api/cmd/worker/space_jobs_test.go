package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestSpaceWorkerPrerequisites(t *testing.T) {
	t.Setenv("DEPLOYMENT_EDITION", "ENTERPRISE")
	const private = "worker-private"
	for _, key := range []string{"KNOWLEDGE_FS_BACKGROUND_DATABASE_URL", "DIFY_INNER_API_KEY", "DIFY_INNER_API_URL", "BILLING_API_URL", "BILLING_API_SECRET_KEY"} {
		t.Setenv(key, private)
	}
	for _, edition := range []string{"ENTERPRISE", "CLOUD"} {
		t.Setenv("DEPLOYMENT_EDITION", edition)
		if err := checkSpaceEnvironment(); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"KNOWLEDGE_FS_BACKGROUND_DATABASE_URL", "DIFY_INNER_API_KEY", "DIFY_INNER_API_URL", "BILLING_API_URL", "BILLING_API_SECRET_KEY"} {
		t.Setenv(key, " ")
		if err := checkSpaceEnvironment(); err == nil || strings.Contains(err.Error(), private) {
			t.Fatal(key, err)
		}
		t.Setenv(key, private)
	}
	t.Setenv("DEPLOYMENT_EDITION", "COMMUNITY")
	if checkSpaceEnvironment() == nil {
		t.Fatal("incompatible scheduling configuration accepted")
	}
}

func TestSpaceQueuesStopBeforeClaim(t *testing.T) {
	srv := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: srv.Addr()})
	defer func() { _ = cache.Close() }()
	jobs := &repo.SpaceJobs{Cache: cache, Cloud: true, Prefix: "scope:"}
	cfg := config.SpaceBackground{Enabled: true, Engine: filepath.Join(t.TempDir(), "worker.mjs"), Interval: time.Second, Timeout: 5 * time.Minute}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := func() error { return runSpaceJobs(ctx, cfg, jobs, true, slog.Default()) }
	t.Setenv("DEPLOYMENT_EDITION", "CLOUD")
	t.Setenv("KNOWLEDGE_FS_BACKGROUND_DATABASE_URL", "")
	if err := start(); err == nil || !strings.Contains(err.Error(), "KNOWLEDGE_FS_BACKGROUND_DATABASE_URL") {
		t.Fatal(err)
	}
	for _, key := range []string{"KNOWLEDGE_FS_BACKGROUND_DATABASE_URL", "DIFY_INNER_API_KEY", "DIFY_INNER_API_URL", "BILLING_API_URL", "BILLING_API_SECRET_KEY"} {
		t.Setenv(key, "test")
	}
	if err := start(); err == nil || !strings.Contains(err.Error(), "executor bundle") {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.Engine, []byte("process.exit(1)"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := start(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if srv.CommandCount() != 0 {
		t.Fatal("cancelled worker contacted Redis", srv.CommandCount())
	}
}
