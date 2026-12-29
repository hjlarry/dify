package repo

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAppSessionUser(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	tenant, first, second, legacy := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES
    ($2,$1,'first','workflow',false,false),($3,$1,'second','workflow',false,false)`, tenant, first, second)
	pgtest.Exec(t, db, `INSERT INTO end_users(id,tenant_id,app_id,type,session_id) VALUES
    ($3,$1,$2,'old','DEFAULT-USER'),(gen_random_uuid(),$1,$2,'app-deploy','external')`, tenant, first, legacy)
	store := New(db, "")
	user, err := store.TriggerUser(ctx, tenant, first, "")
	if err != nil || user.EndUserID != legacy || user.SessionID != "DEFAULT-USER" {
		t.Fatalf("legacy session %+v: %v", user, err)
	}
	other, err := store.TriggerUser(ctx, tenant, second, "")
	if err != nil || other.EndUserID == legacy || other.EndUserID == "" {
		t.Fatalf("other app %+v: %v", other, err)
	}
	if _, err := store.TriggerUser(ctx, uuid.NewString(), first, ""); !errors.Is(err, domain.ErrAppMissing) {
		t.Fatalf("other tenant %v", err)
	}
	if u, err := store.MCPUser(ctx, tenant, first, "DEFAULT-USER", ""); err != nil || u.EndUserID != "" {
		t.Fatal("uninitialized MCP session", u, err)
	}
	ids := make(chan string, 8)
	for range cap(ids) {
		go func() {
			u, err := store.MCPUser(ctx, tenant, first, "external", "client@1")
			if err != nil {
				t.Error(err)
			}
			ids <- u.EndUserID
		}()
	}
	id := <-ids
	for i := 1; i < cap(ids); i++ {
		if next := <-ids; next != id || id == "" {
			t.Errorf("concurrent users %q / %q", id, next)
		}
	}
	var total, valid int
	err = db.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE (id=$2 AND type='trigger') OR (id=$3 AND type='mcp' AND external_user_id IS NULL AND is_anonymous AND name='client@1') OR (type='app-deploy' AND session_id='external')) FROM end_users WHERE app_id=$1`, first, legacy, id).Scan(&total, &valid)
	if err != nil || total != 3 || valid != 3 {
		t.Fatalf("total=%d valid=%d: %v", total, valid, err)
	}
}
