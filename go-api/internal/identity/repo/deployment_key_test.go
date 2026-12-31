package repo

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type interruptedKeyStorage struct {
	blob.Store
	after func()
}

func (s interruptedKeyStorage) Create(ctx context.Context, path string, data []byte) error {
	if err := s.Store.Create(ctx, path, data); err != nil {
		return err
	}
	s.after()
	return nil
}

func TestDeploymentKeyFence(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	sessions := NewSessions(client, "dify")
	s := New(db, t.TempDir())
	for _, fault := range []string{"lease", "identity", "reference", "second setup"} {
		t.Run(fault, func(t *testing.T) {
			id := uuid.NewString()
			lock := "dify:deployment-credentials:initialize:" + id
			pgtest.Exec(t, db, "DELETE FROM dify_setups")
			pgtest.Exec(t, db, "INSERT INTO dify_setups(version,instance_id) VALUES('1.21.1',$1)", id)
			fired := false
			s.Keys.Objects = interruptedKeyStorage{blob.Local{Root: s.Keys.Root}, func() {
				fired = true
				if server.TTL(lock) != 120*time.Second {
					t.Fatal("missing initialization lease")
				}
				switch fault {
				case "lease":
					server.Del(lock)
				case "identity":
					pgtest.Exec(t, db, "UPDATE dify_setups SET instance_id=$1", uuid.NewString())
				case "reference":
					pgtest.Exec(t, db, "UPDATE dify_setups SET deployment_credential_key_ref='other'")
				case "second setup":
					pgtest.Exec(t, db, "INSERT INTO dify_setups(version,instance_id) VALUES('old',$1)", uuid.NewString())
				}
			}}
			if err := s.ProvisionDeploymentKey(ctx, sessions); err == nil || !fired {
				t.Fatal("missing failure", err)
			}
			var n int
			if err := db.QueryRow(ctx, "SELECT count(*) FROM dify_setups WHERE deployment_credential_key_ref IS NOT NULL AND deployment_credential_key_ref<>'other'").Scan(&n); err != nil || n != 0 {
				t.Fatal("published after lost ownership", n, err)
			}
			if server.Exists(lock) {
				t.Fatal("unreleased lock")
			}
			if fault == "lease" {
				s.Keys.Objects = nil
				done := make(chan error, 4)
				for range cap(done) {
					go func() { done <- s.ProvisionDeploymentKey(ctx, sessions) }()
				}
				for range cap(done) {
					if err := <-done; err != nil {
						t.Fatal(err)
					}
				}
				var public string
				if err := db.QueryRow(ctx, "SELECT deployment_credential_key_ref FROM dify_setups").Scan(&public); err != nil {
					t.Fatal(err)
				}
				if _, err := s.Keys.Load(ctx, id, true, public); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
