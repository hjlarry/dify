//go:build cliinterop

package acceptance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestDeviceCLIJourney(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	stop := d.start("api")
	d.Login()
	home := t.TempDir()
	run := func(fail bool, argv ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bun", append([]string{"--no-install", "./bin/dev.js"}, argv...)...)
		cmd.Dir = "../../../cli"
		cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "CI=1", "NO_COLOR=1", "PATH=" + os.Getenv("PATH"), "DIFY_CONFIG_DIR=" + filepath.Join(home, "config")}
		var out, log bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &log
		err := cmd.Run()
		if strings.Contains(out.String()+log.String(), "dfoa_") {
			t.Fatal("token in output")
		}
		if (err != nil) != fail {
			t.Fatalf("difyctl %s failed expectation, status %v", argv[0], err)
		}
		if fail {
			return log.String() + out.String()
		}
		return out.String()
	}
	start := func() string {
		r := run(false, "login", "--no-wait", "--no-browser", "--no-keyring", "--insecure", "--server", d.URL)
		var m object
		if json.Unmarshal([]byte(r), &m) != nil || m["status"] != "pending" || m["verification_uri"] != d.URL+"/device" {
			t.Fatal("expected a pending device login")
		}
		user := m["user_code"].(string)
		body, _ := d.service("", "GET", "/openapi/v1/oauth/device/lookup?user_code="+user, nil, 200)
		if !strings.Contains(string(body), "difyctl") {
			t.Fatal("client")
		}
		return user
	}
	decide := func(user, action string) {
		b, _ := json.Marshal(object{"user_code": user})
		d.Do("POST", "/openapi/v1/oauth/device/"+action, "application/json", bytes.NewReader(b), 200)
	}
	user := start()
	decide(user, "approve")
	stop()
	d.start("api")
	auth := run(false, "login", "--resume")
	if !strings.Contains(auth, d.Tenant) {
		t.Fatal("missing default workspace")
	}
	w := run(false, "get", "workspace")
	if !strings.Contains(w, d.Tenant) {
		t.Fatal("get workspace did not include the owner workspace")
	}
	run(false, "logout")
	var active int
	if err := d.Storage.PG.QueryRow(t.Context(), "SELECT count(*) FROM oauth_access_tokens WHERE account_id=$1 AND revoked_at IS NULL", d.Account).Scan(&active); err != nil || active != 0 {
		t.Fatal("revocation", active, err)
	}
	user = start()
	decide(user, "deny")
	denied := run(true, "login", "--resume")
	if !strings.Contains(strings.ToLower(denied), "denied") {
		t.Fatal("CLI did not report denial")
	}

}
