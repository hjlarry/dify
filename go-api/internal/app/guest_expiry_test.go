package app_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestGuestConnectionExpiry(t *testing.T) {
	h, d := personalHost(t)
	g, first, legacy, other := seedGuestConnections(t, h)
	db, ctx, store := h.Storage.PG, t.Context(), h.svc.Apps
	client := seedPersonalClient(t, h)
	grant, err := h.svc.Personal.SealTenantString(ctx, g.Tenant, `{"refresh_token":"old-grant"}`)
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, `UPDATE end_user_connections SET encrypted_credentials=$2,oauth_client_id='demo',oauth_client_configuration_id=$3,oauth_client_fingerprint=$4,oauth_plugin_unique_identifier=$5 WHERE id=$1`, legacy, grant, client.Configuration, client.Fingerprint, client.Artifact)
	cutoff := time.Date(2025, 12, 1, 0, 0, 0, 123456000, time.UTC)
	pgtest.Exec(t, db, `UPDATE end_user_connections SET last_active_at=$1`, cutoff.Add(-time.Microsecond))
	owned, exact := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO end_user_connections(id,tenant_id,end_user_id,account_id,provider,credential_type,name,encrypted_credentials,status,last_active_at)
 VALUES($1,$3,NULL,$4,'org/demo/search','api-key','Account','irrelevant','connected','2000-01-01'),
 ($2,$3,$5,NULL,'org/demo/search','api-key','Exact','irrelevant','connected',$6)`, owned, exact, g.Tenant, h.Account, g.User, cutoff)
	list := func(cursor connection.Inactive, batch int) []connection.Inactive {
		t.Helper()
		page, err := store.InactiveGuests(ctx, cutoff, cursor, batch)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	page := list(connection.Inactive{}, 1)
	if len(page) != 1 || page[0].ID != first || !page[0].Activity.Equal(cutoff.Add(-time.Microsecond)) {
		t.Fatal(page)
	}
	next := list(page[0], 10)
	if len(next) != 1 || next[0].ID != legacy || next[0].Guest != g {
		t.Fatal(next)
	}
	sweep := func() {
		t.Helper()
		if err := h.svc.SweepGuestConnections(ctx, cutoff, 1, slog.Default()); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SELECT id FROM end_user_connections WHERE id=$1 FOR UPDATE`, first); err != nil {
		t.Fatal(err)
	}
	sweep()
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if pending := list(connection.Inactive{}, 5); len(pending) != 1 || pending[0].ID != first {
		t.Fatal(pending)
	}
	if d.revocations.Load() != 1 || d.revoked.Load() == nil || d.revoked.Load().Credentials["refresh_token"] != "old-grant" {
		t.Fatal("revocation not attempted")
	}
	// The candidate list can become stale during a sweep.
	pgtest.Exec(t, db, `UPDATE end_users SET account_id=$2 WHERE id=$1`, g.User, h.Account)
	if row, err := store.ExpireGuest(ctx, page[0], cutoff); err != nil || row.Info.ID != "" {
		t.Fatal("linked guest expired", err)
	}
	pgtest.Exec(t, db, `UPDATE end_users SET account_id=NULL WHERE id=$1`, g.User)
	if err = store.RecordGuestUse(ctx, g, connection.Guard{ID: first, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if row, err := store.ExpireGuest(ctx, page[0], cutoff); err != nil || row.Info.ID != "" {
		t.Fatal("recently used grant expired", err)
	}
	sweep()
	var count int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM end_user_connections WHERE id IN ($1,$2,$3,$4)`, first, owned, exact, other).Scan(&count); err != nil || count != 4 || d.revocations.Load() != 1 {
		t.Fatal("wrong sweep scope", err, count, d.revocations.Load())
	}
}
