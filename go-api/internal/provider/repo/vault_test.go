package repo_test

import (
	"context"
	"crypto/sha3"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestTenantCredentialRoundTrip(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.Open(t)
	cache := miniredis.RunT(t)
	redisDB := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	t.Cleanup(func() { _ = redisDB.Close() })
	vault := repo.Vault{Pool: pool, Keys: crypto.CredentialKeys{Root: t.TempDir(), Cache: redisDB, Prefix: "test"}}
	tenant, other := uuid.NewString(), uuid.NewString()
	public, err := vault.Keys.Create(ctx, tenant, false)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, err := vault.Keys.Create(ctx, other, false)
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, pool, "INSERT INTO tenants(id,name,encrypt_public_key) VALUES($1,'A',$2),($3,'B',$4)", tenant, public, other, otherPub)
	fields := []string{"token", "pass", "empty", "optional"}
	c := domain.Credentials{"token": "unit-secret-value", "pass": "short", "url": "https://unit.example", "empty": "", "enabled": true, "number": json.Number("9007199254740993")}
	stored, err := vault.Encrypt(ctx, tenant, c, fields)
	if err != nil || strings.Contains(stored, "unit-secret-value") || strings.Contains(stored, "short") || !strings.Contains(stored, "https://unit.example") {
		t.Fatal("incorrect storage projection", err)
	}
	if c["token"] != "unit-secret-value" {
		t.Fatal("mutated caller")
	}
	assertRead := func() {
		clear, err := vault.Decrypt(ctx, tenant, stored, fields)
		if err != nil || clear["token"] != c["token"] || clear["pass"] != "short" || clear["empty"] != "" || clear["enabled"] != true || clear["number"] != c["number"] {
			t.Error("credential mismatch", err)
		}
	}
	assertRead()
	path := "privkeys/" + tenant + "/private.pem"
	key := fmt.Sprintf("test:tenant_privkey:%x", sha3.Sum256([]byte(path)))
	if ttl := cache.TTL(key); ttl != 120*time.Second {
		t.Fatal(ttl)
	}
	data, err := cache.Get(key)
	if err != nil || !strings.Contains(data, "PRIVATE KEY") {
		t.Fatal(err)
	}
	if _, err = vault.Decrypt(ctx, other, stored, fields); !errors.Is(err, domain.ErrCredentials) {
		t.Fatal("unrelated workspace decrypted credentials")
	}
	foreign, err := os.ReadFile(filepath.Join(vault.Keys.Root, "privkeys", other, "private.pem"))
	if err != nil {
		t.Fatal(err)
	}
	_ = cache.Set(key, string(foreign))
	assertRead()
	if restored, _ := cache.Get(key); restored != data {
		t.Fatal("stale key not replaced")
	}
	if err := os.Remove(filepath.Join(vault.Keys.Root, path)); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(assertRead)
	}
	wg.Wait()
	cache.FastForward(120 * time.Second)
	if _, err := vault.Decrypt(ctx, tenant, stored, fields); !errors.Is(err, domain.ErrCredentials) {
		t.Fatal("expired key reused", err)
	}
	malformed := `{"token":"not-a-credential"}`
	if _, err := vault.Decrypt(ctx, other, malformed, fields); !errors.Is(err, domain.ErrCredentials) || strings.Contains(err.Error(), "not-a-credential") {
		t.Fatal("malformed credential surfaced")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := vault.Decrypt(cancelled, tenant, stored, fields); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	masked := c.Masked(fields)
	if masked["token"] != "unit-s************ue" || masked["pass"] != "********************" || masked["url"] != c["url"] {
		t.Fatal("mask mismatch")
	}
	update := domain.Credentials{"token": domain.Hidden, "url": "https://other.example"}
	if _, err := update.Restore(nil, fields); err == nil {
		t.Fatal("accepted placeholder on creation")
	}
	got, err := update.Restore(c, fields)
	if err != nil || got["token"] != c["token"] || got["url"] != update["url"] {
		t.Fatal("masked field lost", err)
	}
}

func TestPythonStoredCredentials(t *testing.T) {
	raw, err := os.ReadFile("../../../golden/fixtures/crypto_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	type pair struct {
		Value string `json:"plaintext"`
		Token string `json:"ciphertext_b64"`
	}
	var examples struct {
		Private string `json:"rsa_private_pem"`
		Public  string `json:"rsa_public_pem"`
		Legacy  pair   `json:"legacy_rsa_case"`
		Hybrid  []pair `json:"hybrid_cases"`
	}
	if err := json.Unmarshal(raw, &examples); err != nil {
		t.Fatal(err)
	}
	cache := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	v := repo.Vault{Pool: pgtest.Open(t), Keys: crypto.CredentialKeys{Root: t.TempDir(), Cache: client}}
	tenant := uuid.NewString()
	pgtest.Exec(t, v.Pool, "INSERT INTO tenants(id,name,encrypt_public_key) VALUES($1,'Legacy',$2)", tenant, examples.Public)
	key := fmt.Sprintf("tenant_privkey:%x", sha3.Sum256([]byte("privkeys/"+tenant+"/private.pem")))
	if err := cache.Set(key, examples.Private); err != nil {
		t.Fatal(err)
	}
	got, err := v.Decrypt(t.Context(), tenant, examples.Legacy.Token, []string{"openai_api_key"})
	if err != nil || got["openai_api_key"] != examples.Legacy.Value {
		t.Fatal("legacy single token mismatch", err)
	}
	for _, p := range examples.Hybrid {
		raw, _ := json.Marshal(map[string]string{"api_key": p.Token})
		got, err := v.Decrypt(t.Context(), tenant, string(raw), []string{"api_key"})
		if err != nil || got["api_key"] != p.Value {
			t.Fatal("Python credential could not be read", err)
		}
	}
}
