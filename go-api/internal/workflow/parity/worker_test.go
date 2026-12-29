package parity

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestPythonPauseGoWorkerResume(t *testing.T) {
	c, s, o, task, token := preparePythonPause(t, "resume")
	dir := t.TempDir()
	binary := filepath.Join(dir, "worker")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "./cmd/worker")
	build.Dir = "../../.."
	if data, err := build.CombinedOutput(); err != nil {
		t.Fatal(string(data), err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cfg := c.Auth.Config
	worker := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Dir = dir
		cmd.Env = []string{
			"DATABASE_URL=" + c.Storage.PG.Config().ConnString(), "REDIS_URL=redis://" + c.Storage.Redis.Options().Addr,
			"STORAGE_LOCAL_PATH=" + cfg.StoragePath, "SECRET_KEY=" + cfg.SecretKey,
			"PLUGIN_DAEMON_URL=" + cfg.PluginDaemonURL, "PLUGIN_DAEMON_KEY=" + cfg.PluginDaemonKey,
			"KEYWORD_DATA_SOURCE_TYPE=file",
		}
		return cmd
	}
	if out, err := worker("-cutover", "database").CombinedOutput(); err == nil || !strings.Contains(string(out), `"legacy_paused":1`) {
		t.Fatalf("unclaimed Python pause not reported: %v %s", err, out)
	}
	// A dry run must not consume the pause. The import can be repeated after
	// losing the first process before any form submission has been received.
	for i, mode := range []string{"check", "import", "import"} {
		out, err := worker("-pauses", mode).CombinedOutput()
		if err != nil || !strings.Contains(string(out), fmt.Sprintf(`"count":%d`, []int{1, 1, 0}[i])) {
			t.Fatalf("%s: %v %s", mode, err, out)
		}
	}
	if out, err := worker("-cutover", "database").CombinedOutput(); err != nil || !strings.Contains(string(out), `"go_paused":1`) {
		t.Fatalf("adopted pause: %v %s", err, out)
	}
	if err := s.SubmitForm(ctx, o.Principal(), "debugger", token, "approve", engine.Fields{}); err != nil {
		t.Fatal(err)
	}
	if out, err := worker("-cutover", "database").CombinedOutput(); err != nil || !strings.Contains(string(out), `"go_ready":1`) {
		t.Fatalf("ready to resume: %v %s", err, out)
	}
	if err := s.SubmitForm(ctx, o.Principal(), "debugger", token, "approve", engine.Fields{}); err == nil {
		t.Fatal("accepted duplicate submission")
	}

	var log bytes.Buffer
	cmd := worker()
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer func() {
		if done == nil {
			return
		}
		_ = cmd.Process.Signal(os.Interrupt)
		if err := <-done; err != nil {
			t.Error(err, log.String())
		}
	}()
	for {
		row, err := s.Runs.Get(ctx, o.Principal(), o.Run)
		if err != nil {
			t.Fatal(err)
		}
		if row.Terminal() {
			break
		}
		select {
		case err := <-done:
			done = nil
			t.Fatalf("worker exited before completion: %v %s", err, log.String())
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	// A queued redelivery racing the final commit must not re-enter the graph.
	if ok, err := s.Worker().RunOnce(ctx, o.Run); err != nil || ok {
		t.Fatalf("duplicate delivery: %v %v", ok, err)
	}
	checkResumedRun(t, s, o, task)
	var attempts, terminals, extra int
	err := c.Storage.PG.QueryRow(ctx, `SELECT j.attempt,
  (SELECT count(*) FROM go_workflow_events WHERE run_id=j.run_id AND kind='workflow_finished'),
  (SELECT count(*) FROM workflow_node_executions WHERE workflow_run_id=j.run_id AND node_type='tool')
  FROM go_workflow_jobs j WHERE j.run_id=$1 AND state='finished' AND admitted_at IS NOT NULL AND lease IS NULL`, o.Run).Scan(&attempts, &terminals, &extra)
	if err != nil || attempts != 1 || terminals != 1 || extra != 0 {
		t.Fatalf("attempts=%d terminals=%d extra tools=%d: %v", attempts, terminals, extra, err)
	}
}
