package repo

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestDeviceTokenRotation(t *testing.T) {
	db := pgtest.Open(t)
	s := New(db, t.TempDir())
	ctx := t.Context()
	account := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO accounts(id,name,email,status) VALUES($1,'Owner','owner@example.org','active')`, account)
	input := domain.DeviceToken{Client: "difyctl", Label: "笔记本", Email: "owner@example.org", Issuer: "dify:account", Account: account, Prefix: "dfoa_", Expires: time.Now().Add(time.Hour)}
	issue := func(in domain.DeviceToken) domain.DeviceRotation {
		t.Helper()
		in.Digest = domain.OAuthDigest(uuid.NewString())
		rotation, err := s.RotateDeviceToken(ctx, in)
		if err != nil || uuid.Validate(rotation.ID) != nil || rotation.Digest != in.Digest {
			t.Fatal(err)
		}
		return rotation
	}
	check := func(v domain.DeviceRotation, live bool) {
		t.Helper()
		ok, err := s.DeviceTokenLive(ctx, v.ID, v.Digest)
		if err != nil || ok != live {
			t.Fatal("liveness", live, err)
		}
	}
	undo := func(v domain.DeviceRotation, want bool) {
		t.Helper()
		ok, err := s.UndoDeviceToken(ctx, v)
		if err != nil || ok != want {
			t.Fatal("rollback", ok, want, err)
		}
	}
	first := issue(input)
	if first.Previous != nil {
		t.Fatal("new row overwrote a session")
	}
	check(first, true)
	bearer, err := s.OAuthBearer(ctx, domain.OAuthCredential{Resource: domain.OpenAPIResource, Digest: first.Digest})
	if err != nil || bearer.Account != account || bearer.Token != first.ID {
		t.Fatal(bearer, err)
	}
	pgtest.Exec(t, db, `UPDATE oauth_access_tokens SET last_used_at=now() WHERE id=$1`, first.ID)
	snapshot := func(id string) string {
		t.Helper()
		var row string
		if err := db.QueryRow(ctx, `SELECT row_to_json(k)::text FROM oauth_access_tokens k WHERE id=$1`, id).Scan(&row); err != nil {
			t.Fatal(err)
		}
		return row
	}
	before := snapshot(first.ID)
	next := issue(input)
	if next.ID == first.ID || next.Previous == nil || next.Previous.ID != first.ID || next.Previous.LastUsed.IsZero() {
		t.Fatal("rotation")
	}
	check(next, true)
	check(first, false)
	undo(first, false)
	bad := next
	bad.Digest = first.Digest
	undo(bad, false)
	undo(next, true)
	check(first, true)
	check(next, false)
	if snapshot(first.ID) != before {
		t.Fatal("rollback did not restore original row")
	}
	second := issue(input)
	third := issue(input)
	undo(second, false)
	check(third, true)
	pgtest.Exec(t, db, `UPDATE oauth_access_tokens SET revoked_at=now(),token_hash=NULL WHERE id=$1`, third.ID)
	undo(third, false)
	check(third, false)
	revoked := snapshot(third.ID)
	fourth := issue(input)
	check(fourth, true)
	undo(fourth, true)
	if snapshot(third.ID) != revoked {
		t.Fatal("rollback changed revoked token")
	}
	other := input
	other.Label = "other"
	insert := issue(other)
	check(insert, true)
	undo(insert, true)
	check(insert, false)
	undo(insert, false)
	other.Expires = time.Now().Add(-time.Minute)
	expired := issue(other)
	check(expired, false)
}

// spec: openapi-auth/relogin-replaces-the-previous-credential-of-the-device
func TestDeviceTokenIsolatesGrants(t *testing.T) {
	db := pgtest.Open(t)
	ctx := t.Context()
	s := New(db, t.TempDir())
	id := uuid.NewString()
	external := domain.DeviceToken{Client: "difyctl", Label: "host", Email: "external@example.org", Issuer: "sso", Prefix: "dfoe_", Digest: domain.OAuthDigest(id), Expires: time.Now().Add(time.Hour)}
	pgtest.Exec(t, db, `INSERT INTO oauth_access_tokens(id,subject_email,subject_issuer,client_id,device_label,prefix,token_hash,expires_at,revoked_at,grant_id) VALUES($1,$2,$3,$4,$5,'dfoa_',NULL,now(),now(),gen_random_uuid())`, id, external.Email, external.Issuer, external.Client, external.Label)
	r, err := s.RotateDeviceToken(ctx, external)
	if err != nil || r.Previous != nil {
		t.Fatal("grant was treated as device", err)
	}
	b, err := s.OAuthBearer(ctx, domain.OAuthCredential{External: true, Digest: r.Digest, Resource: domain.OpenAPIResource})
	if err != nil || b.Token != r.ID || b.Account != "" || b.Issuer != "sso" {
		t.Fatal(b, err)
	}
	if ok, err := s.UndoDeviceToken(ctx, r); err != nil || !ok {
		t.Fatal(ok, err)
	}
	var preserved bool
	if err := db.QueryRow(ctx, `SELECT grant_id IS NOT NULL AND revoked_at IS NOT NULL FROM oauth_access_tokens WHERE id=$1`, id).Scan(&preserved); err != nil || !preserved {
		t.Fatal(err)
	}
}

func TestDeviceActiveEmail(t *testing.T) {
	db := pgtest.Open(t)
	s := New(db, t.TempDir())
	pgtest.Exec(t, db, `INSERT INTO accounts(name,email,status,normalized_email) VALUES('Owner','Case@example.org','active','alias@example.org'),('Old','old@example.org','banned','old@example.org')`)
	for email, want := range map[string]bool{" Case@Example.ORG ": true, "case@example.org": true, "alias@example.org": false, "old@example.org": false, "": false} {
		if got, err := s.ActiveDeviceEmail(t.Context(), email); got != want || err != nil {
			t.Error(email, got, err)
		}
	}
}
