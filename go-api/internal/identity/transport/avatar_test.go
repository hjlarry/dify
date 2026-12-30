package transport_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAccountAvatarReferences(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	f.auth.Config.FilesURL = "https://assets.example.org"
	const profile = "/console/api/account/profile"
	const avatar = "/console/api/account/avatar"
	p := payload(f.expect("GET", profile, "", jar, 200))
	owner := p["id"].(string)
	f.expect("GET", avatar, "", jar, 422)
	f.expect("GET", avatar+"?avatar=missing", "", jar, 404)
	external := "https://example.org/avatar.jpg?k=1&n=2"
	d := payload(f.expect("GET", avatar+"?avatar="+url.QueryEscape(external), "", jar, 200))
	if d["avatar_url"] != external {
		t.Fatal(d)
	}
	add := func(account, role, ext, media string) string {
		id := uuid.NewString()
		pgtest.Exec(t, f.db, `insert into upload_files(id,tenant_id,storage_type,key,name,size,extension,mime_type,created_by,created_by_role)
 values ($1,$2,'local','avatar','head',20,$3,$4,$5,$6)`, id, uuid.NewString(), ext, media, account, role)
		return id
	}
	body := func(id string) string { return fmt.Sprintf(`{"avatar":%q,"name":"Updated"}`, id) }
	for _, id := range []string{add(uuid.NewString(), "account", "png", "image/png"), add(owner, "end_user", "png", "image/png"), add(owner, "account", "svg", "image/svg+xml"), add(owner, "account", "gif", "image/jpeg")} {
		f.expect("GET", avatar+"?avatar="+id, "", jar, 404)
		if got := payload(f.expect("PATCH", profile, body(id), jar, 400)); got["code"] != "invalid_param" {
			t.Fatal(got)
		}
	}
	legacy := add(owner, "account", "webp", "image/png")
	f.expect("GET", avatar+"?avatar="+legacy, "", jar, 200)
	f.expect("PATCH", profile, body(legacy), jar, 400)
	if p = payload(f.expect("GET", profile, "", jar, 200)); p["name"] != "Alice" {
		t.Fatal(p)
	}
	id := add(owner, "account", "JpG", "IMAGE/JPEG")
	d = payload(f.expect("GET", avatar+"?avatar="+id, "", jar, 200))
	signed, err := url.Parse(d["avatar_url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	q := signed.Query()
	if signed.Host != "assets.example.org" || signed.Path != "/files/"+id+"/file-preview" || !(crypto.Preview{Secret: f.auth.Config.SecretKey, Timeout: time.Minute}).Verify("file", id, q.Get("timestamp"), q.Get("nonce"), q.Get("sign"), time.Now()) {
		t.Fatal("preview signature or URL")
	}
	p = payload(f.expect("PATCH", profile, body(strings.ToUpper(id)), jar, 200))
	if p["avatar"] != id || p["avatar_url"] != "https://studio.example.org/console/api/accounts/"+owner+"/avatars/"+id {
		t.Fatal(p)
	}
	if _, err = f.auth.Accounts.AvatarTenant(t.Context(), owner, id, true); err != nil {
		t.Fatal(err)
	}
	f.expect("PATCH", profile, body(external), jar, 200)
	if _, err = f.auth.Accounts.AvatarTenant(t.Context(), owner, id, true); err == nil {
		t.Fatal("former avatar is still current")
	}
}
