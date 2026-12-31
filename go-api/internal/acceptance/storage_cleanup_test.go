package acceptance_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const orphanObjectsCommand = "remove-orphaned-files-on-storage"

func TestOrphanObjectCommand(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant := uuid.NewString()
	root := d.dir + "/storage"
	store := blob.Local{Root: root}
	keys := []string{"image_files/a.png", "tools/a/b.png", "upload_files/t/c.txt", "image_files2/a.png", "private_keys/tenant/a.pem", "tools/owned", "upload_files/owned", "image_files/paused", "image_files/late"}
	for _, k := range keys {
		if err := store.Create(ctx, k, []byte("abc")); err != nil {
			t.Fatal(err)
		}
	}
	pgtest.Exec(t, db, `INSERT INTO tool_files(user_id,tenant_id,file_key,mimetype,name,size) VALUES(gen_random_uuid(),$1,$2,'text/plain','tool',3)`, tenant, keys[5])
	d.legacyUpload(tenant, keys[6])
	pgtest.Exec(t, db, `INSERT INTO workflow_pauses(workflow_id,workflow_run_id,state_object_key) VALUES(gen_random_uuid(),gen_random_uuid(),$1)`, keys[7])
	check := func(removed int) {
		t.Helper()
		for i, k := range keys {
			data, err := os.ReadFile(filepath.Join(root, k))
			if i < removed {
				if !errors.Is(err, fs.ErrNotExist) {
					t.Fatal("not removed", i, err)
				}
			} else if err != nil || string(data) != "abc" {
				t.Fatal("lost object", i, err)
			}
		}
	}
	out := d.operatorCommand(false, "", orphanObjectsCommand, "-f")
	if !strings.Contains(out, "--writers-stopped") {
		t.Fatal(out)
	}
	out = d.run("worker", orphanObjectsCommand, "--dry-run")
	if !strings.Contains(out, `"objects":4`) || strings.Contains(out, "private_keys") || strings.Contains(out, "/owned") {
		t.Fatal(out)
	}
	d.operatorCommand(false, "n\n", orphanObjectsCommand, "--writers-stopped")
	link := root + "/upload_files/link"
	if err := os.Symlink("../private_keys", link); err != nil {
		t.Fatal(err)
	}
	d.operatorCommand(false, "", orphanObjectsCommand, "--force", "--writers-stopped")
	check(0)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	// Acquire an owner after the full scan but before confirmation.
	work, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(work, filepath.Join(d.dir, "worker"), orphanObjectsCommand, "--writers-stopped")
	cmd.Dir, cmd.Env = d.dir, d.env
	var logs bytes.Buffer
	cmd.Stdout = &logs
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	prompt, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	question, err := bufio.NewReader(prompt).ReadString(':')
	if err != nil || !strings.Contains(question, "4 unregistered") {
		t.Fatal(question, err)
	}
	d.legacyUpload(tenant, keys[8])
	if _, err = in.Write([]byte("y\n")); err != nil {
		t.Fatal(err)
	}
	_ = in.Close()
	if err = cmd.Wait(); err != nil || !strings.Contains(logs.String(), `"removed":3`) || !strings.Contains(logs.String(), `"new_owners":1`) {
		t.Fatal(err, logs.String())
	}
	check(3)
	out = d.run("worker", orphanObjectsCommand, "-f", "--writers-stopped")
	if !strings.Contains(out, `"objects":0`) {
		t.Fatal(out)
	}
	check(3)
}
