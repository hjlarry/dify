package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestSpaceCommandGuards(t *testing.T) {
	const id = "00000000-0000-0000-0000-000000000001"
	const tenant = " --tenant-id " + id
	const space = tenant + " --knowledge-space-id " + id + " --knowledge-space-revision 0"
	const version = tenant + " --expected-cas-version 0"
	reject := func(command, want string) {
		t.Helper()
		err := runSpaceManagement(t.Context(), config.Config{}, nil, "knowledge-fs-control-space", strings.Fields(command), io.Discard)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: got %v, want %q", command, err, want)
		}
	}
	for name := range knowledgeSpaceCommands {
		reject(name+" --invalid-option", "flag provided but not defined")
	}
	for _, tc := range []struct{ cmd, want string }{
		{"register extra", "positional"},
		{"register", "--tenant-id"},
		{"register" + tenant, "--knowledge-space-id"},
		{"register" + space, "--owner-account-id"},
		{"repair" + space, "--control-space-id"},
		{"workspace-delete-request", "--tenant-id"},
		{"workspace-delete-finalize" + tenant + " --apply", "--acknowledge-control-plane-purge"},
		{"orphan-report --limit 10001", "--limit"},
		{"status --tenant-id invalid", "--tenant-id"},
		{"cleanup-status" + tenant, "--request-id"},
		{"cleanup-start --apply", "--acknowledge-irreversible"},
		{"cleanup-complete --apply", "--acknowledge-executed"},
		{"cleanup-request extra", "positional"},
		{"shadow-start", "--tenant-id"},
		{"shadow-start" + tenant, "--expected-cas-version"},
		{"issue-approve" + tenant, "--account-id"},
		{"shadow-approve" + tenant + " --account-id " + id + " --diff-key test --at 2024-10-01T00:00:00", "explicit timezone"},
		{"legacy-dashboard", "--tenant-id"},
		{"legacy-dashboard" + tenant + " --apply", "--expected-cas-version"},
		{"legacy-dashboard" + tenant + " --checked-at invalid", "explicit timezone"},
		{"freeze" + tenant, "--expected-cas-version"},
		{"freeze" + version + " --at invalid", "explicit timezone"},
		{"cutover" + version + " --at 2024-01-01T00:00:00Z --rollback-cutoff-at 2024-01-01T08:00:00+08:00", "after cutover"},
		{"observe" + tenant, "--expected-cas-version"},
		{"backfill extra", "positional"},
		{"inventory", "--input"},
	} {
		reject(tc.cmd, tc.want)
	}
}

func TestSpaceInventoryRejectsIncompleteBatchBeforeApply(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inventory.jsonl")
	for raw, want := range map[string]string{"  \n": "at least one", "\n\n{invalid": "line 3"} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		err := runSpaceManagement(t.Context(), config.Config{}, nil, "knowledge-fs-control-space", []string{"inventory", "--apply", "--input", path}, io.Discard)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatal(err, want)
		}
	}
}
