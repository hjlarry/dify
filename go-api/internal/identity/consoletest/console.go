// Package consoletest runs a local console with the real setup, login, CSRF
// and workspace middleware plus a disposable PostgreSQL database and Redis.
package consoletest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity"
	"github.com/langgenius/dify/go-api/internal/identity/transport"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type Console struct {
	Web                  transport.Console
	T                    testing.TB
	Mux                  *http.ServeMux
	Storage              *db.Connections
	Auth                 *accounts.Console
	Required             func(http.HandlerFunc) http.HandlerFunc
	Client               *http.Client
	URL, Tenant, Account string
}

func New(t testing.TB, cfg config.Config) *Console {
	t.Helper()
	cache := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	storage := &db.Connections{PG: pgtest.Open(t), Redis: cache}
	cfg.Edition = "COMMUNITY"
	cfg.CommunityTelemetry = config.CommunityTelemetry{}
	cfg.SecretKey = "local-only"
	cfg.StoragePath = t.TempDir()
	cfg.PasswordLogin = true
	cfg.AccessTTL, cfg.RefreshTTL, cfg.LoginLockout = time.Hour, 24*time.Hour, time.Hour
	ports := commercial.NewCommunityPorts()
	mux := httpserver.NewMux()
	console, _ := identity.Register(mux, cfg, storage, ports, ports)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &Console{Web: console, T: t, Mux: mux, Storage: storage, Auth: console.Auth, Required: console.Required, Client: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
}

func (c *Console) Start() {
	c.T.Helper()
	server := httptest.NewServer(c.Mux)
	c.T.Cleanup(server.Close)
	c.URL = server.URL
}

func (c *Console) Login() {
	c.T.Helper()
	c.JSON("POST", "setup", map[string]string{"name": "Owner", "email": "demo@example.test", "password": "Pass123456!", "language": "zh-Hans"}, 201)
	c.SignIn()
	if err := c.Storage.PG.QueryRow(c.T.Context(), "SELECT tenant_id::text,account_id::text FROM tenant_account_joins WHERE current").Scan(&c.Tenant, &c.Account); err != nil {
		c.T.Fatal(err)
	}
}

func (c *Console) SignIn() {
	c.T.Helper()
	c.JSON("POST", "login", map[string]string{"email": "demo@example.test", "password": base64.StdEncoding.EncodeToString([]byte("Pass123456!"))}, 200)
}

func (c *Console) Do(method, path, media string, body io.Reader, want int) []byte {
	c.T.Helper()
	req, err := http.NewRequestWithContext(c.T.Context(), method, c.URL+path, body)
	if err != nil {
		c.T.Fatal(err)
	}
	req.Header.Set("Content-Type", media)
	for _, cookie := range c.Client.Jar.Cookies(req.URL) {
		if cookie.Name == "csrf_token" {
			req.Header.Set("X-CSRF-Token", cookie.Value)
		}
	}
	client := *c.Client
	// Setup creates both workspace and deployment keys. The full race suite
	// runs many independent installations concurrently on the same host.
	if method == http.MethodPost && path == "/console/api/setup" {
		client.Timeout = 30 * time.Second
	}
	r, err := client.Do(req)
	if err != nil {
		c.T.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	b, err := io.ReadAll(r.Body)
	if err != nil || r.StatusCode != want {
		c.T.Fatalf("%s %s returned %d, want %d, %s %v", method, path, r.StatusCode, want, b, err)
	}
	return b
}

func (c *Console) JSON(method, path string, body any, want int) map[string]any {
	c.T.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		c.T.Fatal(err)
	}
	data := c.Do(method, "/console/api/"+path, "application/json", bytes.NewReader(b), want)
	if want == 204 {
		if len(data) != 0 {
			c.T.Fatal("unexpected body")
		}
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		c.T.Fatal(err)
	}
	return doc
}
