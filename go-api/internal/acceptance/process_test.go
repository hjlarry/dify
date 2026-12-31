package acceptance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

type object = map[string]any

// The deployment tests call production binaries with an explicit environment.
// No developer .env, credentials, proxies or language runtimes are inherited.
type deployment struct {
	*consoletest.Console
	cache *miniredis.Miniredis
	dir   string
	env   []string
}

func modelDaemon(t *testing.T) *mock.Daemon {
	t.Helper()
	return mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if !mock.Model(w, c) {
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
}

func (d *deployment) await(what string, ready func() bool) {
	d.T.Helper()
	d.awaitFor(what, 20*time.Second, ready)
}

func (d *deployment) awaitFor(what string, budget time.Duration, ready func() bool) {
	d.T.Helper()
	until := time.Now().Add(budget)
	for !ready() {
		if time.Now().After(until) {
			d.T.Fatal("timed out waiting for " + what)
		}
		time.Sleep(70 * time.Millisecond)
	}
}

// Build once for this test process. Each deployment still has its own
// working directory, PATH, process group, database, Redis and object store.
var binaryDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "dify-acceptance-bin-*")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	binaryDir = dir
	m.Run()
}

var buildDeployment = sync.OnceValue(func() error {
	args := []string{"build", "-o", binaryDir + string(os.PathSeparator)}
	if os.Getenv("DIFY_TEST_COVERDIR") != "" {
		args = append(args, "-cover", "-covermode=atomic")
	}
	build := exec.Command("go", append(args, "./cmd/api", "./cmd/worker", "./cmd/migrate")...)
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		return fmt.Errorf("build: %s %w", out, err)
	}
	return nil
})

func isolated(t *testing.T, pg *pgxpool.Pool, daemon *mock.Daemon) *deployment {
	t.Helper()
	dir := t.TempDir()
	if err := buildDeployment(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"api", "worker", "migrate"} {
		if err := os.Link(filepath.Join(binaryDir, name), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	redis := miniredis.RunT(t)
	socket, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := socket.Addr().String()
	if err = socket.Close(); err != nil {
		t.Fatal(err)
	}
	url := "http://" + addr
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 20 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 6}}
	t.Cleanup(client.CloseIdleConnections)
	d := &deployment{
		Console: &consoletest.Console{T: t, URL: url, Client: client, Storage: &db.Connections{PG: pg}},
		cache:   redis,
		dir:     dir,
		env: []string{
			"DISABLE_TELEMETRY=true", "HOME=" + dir, "PATH=" + dir, "GO_API_ADDR=" + addr, "DATABASE_URL=" + pg.Config().ConnString(),
			"REDIS_URL=redis://" + redis.Addr() + "/0", "SECRET_KEY=" + uuid.NewString(),
			"CONSOLE_API_URL=" + url, "CONSOLE_WEB_URL=" + url, "SERVICE_API_URL=" + url, "FILES_URL=" + url,
			"OPENDAL_FS_ROOT=" + dir + "/storage", "STORAGE_LOCAL_PATH=" + dir + "/storage",
			"ENABLE_EMAIL_PASSWORD_LOGIN=true", "ALLOW_REGISTER=true", "MARKETPLACE_ENABLED=false",
			"KEYWORD_DATA_SOURCE_TYPE=database", "CELERY_WORKER_CONCURRENCY=2",
			"PLUGIN_DAEMON_URL=" + daemon.URL, "PLUGIN_DAEMON_KEY=" + mock.Key,
		},
	}
	// The deployment deliberately has no inherited environment. Forward only
	// an explicit test coverage directory shared by API, worker and migrate.
	if coverDir := os.Getenv("DIFY_TEST_COVERDIR"); coverDir != "" {
		if !filepath.IsAbs(coverDir) {
			t.Fatal("DIFY_TEST_COVERDIR must be absolute")
		}
		d.env = append(d.env, "GOCOVERDIR="+coverDir)
	}
	return d
}

func (d *deployment) run(name string, args ...string) string {
	d.T.Helper()
	cmd := exec.CommandContext(d.T.Context(), filepath.Join(d.dir, name), args...)
	cmd.Dir, cmd.Env = d.dir, d.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		d.T.Fatalf("%s %v: %s %v", name, args, out, err)
	}
	return string(out)
}

func (d *deployment) start(name string) func() {
	d.T.Helper()
	// testing cancels T.Context before running Cleanup. Let stop send
	// SIGTERM and wait for the process to finish draining before killing it.
	ctx, kill := context.WithCancel(context.WithoutCancel(d.T.Context()))
	cmd := exec.CommandContext(ctx, filepath.Join(d.dir, name))
	var output bytes.Buffer
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = d.dir, d.env, &output, &output
	if err := cmd.Start(); err != nil {
		kill()
		d.T.Fatal(err)
	}
	done := make(chan struct{})
	var exit error
	go func() { exit = cmd.Wait(); close(done) }()
	stop := sync.OnceFunc(func() {
		defer kill()
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
			if exit != nil {
				d.T.Errorf("%s exit: %v %s", name, exit, output.String())
			}
		case <-time.After(15 * time.Second):
			kill()
			<-done
			d.T.Errorf("%s shutdown timeout", name)
		}
	})
	d.T.Cleanup(stop)
	if name == "api" {
		ctx, cancel := context.WithTimeout(d.T.Context(), 15*time.Second)
		defer cancel()
		for {
			req, err := http.NewRequestWithContext(ctx, "GET", d.URL+"/health", nil)
			if err != nil {
				d.T.Fatal(err)
			}
			resp, err := d.Client.Do(req)
			if err == nil {
				var health object
				err = json.NewDecoder(resp.Body).Decode(&health)
				_ = resp.Body.Close()
				if resp.StatusCode == 200 && err == nil && health["pid"] == "go-api" {
					break
				}
			}
			select {
			case <-done:
				d.T.Fatalf("%s startup: %v %s", name, exit, output.String())
			case <-ctx.Done():
				d.T.Fatal(ctx.Err())
			case <-time.After(30 * time.Millisecond):
			}
		}
	}
	return stop
}

func (d *deployment) service(key, method, path string, input any, want int, headers ...map[string]string) ([]byte, http.Header) {
	d.T.Helper()
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			d.T.Fatal(err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(d.T.Context(), method, d.URL+path, body)
	if err != nil {
		d.T.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	for _, values := range headers {
		for k, v := range values {
			req.Header.Set(k, v)
		}
	}
	// Use a separate client so that Console cookies cannot grant Service API access.
	c := &http.Client{Transport: d.Client.Transport, Timeout: d.Client.Timeout}
	res, err := c.Do(req)
	if err != nil {
		d.T.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != want {
		d.T.Fatalf("%s %s: got %d, expected %d: %s %v", method, path, res.StatusCode, want, b, err)
	}
	return b, res.Header
}

func (d *deployment) json(key, method, path string, input any, want int, headers ...map[string]string) object {
	d.T.Helper()
	b, _ := d.service(key, method, path, input, want, headers...)
	var doc object
	if err := json.Unmarshal(b, &doc); err != nil {
		d.T.Fatalf("%s: %v %s", path, err, b)
	}
	return doc
}
