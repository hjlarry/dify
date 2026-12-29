package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestMemberInvitationJourney(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	type message struct {
		To            []string
		Subject, HTML string
	}
	delivered := make(chan message, 4)
	mail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m message
		if r.URL.Path != "/emails" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer local" || uuid.Validate(r.Header.Get("Idempotency-Key")) != nil || json.NewDecoder(r.Body).Decode(&m) != nil {
			t.Error("mail request")
			http.Error(w, "invalid", 400)
			return
		}
		select {
		case delivered <- m:
		default:
			t.Error("unexpected mail")
		}
		w.WriteHeader(202)
	}))
	t.Cleanup(mail.Close)
	d.env = append(d.env, "MAIL_TYPE=resend", "RESEND_API_URL="+mail.URL, "RESEND_API_KEY=local", "MAIL_DEFAULT_SEND_FROM=Dify <test@example.org>", "INVITE_EXPIRY_HOURS=2")
	d.start("api")
	d.Login()
	path := openPrefix + "/workspaces/" + d.Tenant + "/members"
	read, write := d.openGrant("openapi:read", d.Tenant), d.openGrant("openapi:write", d.Tenant)
	email := "guest.name+ops@googlemail.com"
	invite := object{"email": email, "role": "admin"}
	d.json(read, "POST", path, invite, 403)
	d.json(write, "POST", path, object{"email": email, "role": "owner"}, 422)
	d.json(write, "POST", path, object{"email": email, "role": "normal", "extra": 1}, 422)
	d.json(write, "POST", path, object{"email": "missing", "role": "normal"}, 422)
	response := d.json(write, "POST", path, invite, 201)
	id := response["member_id"].(string)
	if uuid.Validate(id) != nil || response["tenant_id"] != d.Tenant || response["role"] != "admin" || response["email"] != email || response["result"] != "success" {
		t.Fatal(response)
	}
	first, err := url.Parse(response["invite_url"].(string))
	if err != nil || first.Query().Get("email") != email || first.Path != "/activate" {
		t.Fatal(first, err)
	}
	previous := first.Query().Get("token")
	if uuid.Validate(previous) != nil || d.cache.TTL("member_invite:token:"+previous) != 2*time.Hour {
		t.Fatal("invitation TTL")
	}
	pending := "workspaces/" + d.Tenant + "/members/pending-invitations"
	if list := d.JSON("GET", pending, nil, 200)["invitations"].([]any); len(list) != 1 || list[0].(object)["role"] != "admin" {
		t.Fatal(list)
	}
	console := "workspaces/current/members/invite-email"
	d.JSON("POST", console, object{"emails": []string{}, "role": "admin"}, 422)
	d.JSON("POST", console, object{"emails": []string{email}, "role": "owner"}, 400)
	result := d.JSON("POST", console, object{"emails": []string{strings.ToUpper(email), "guestname@gmail.com", "demo@example.test"}, "role": "editor", "language": "zh-Hans"}, 201)
	rows := result["invitation_results"].([]any)
	if len(rows) != 2 || rows[0].(object)["status"] != "success" || rows[1].(object)["status"] != "failed" {
		t.Fatal(rows)
	}
	link, err := url.Parse(rows[0].(object)["url"].(string))
	if err != nil || link.Query().Get("email") != email {
		t.Fatal(link, err)
	}
	token := link.Query().Get("token")
	if token == previous || d.cache.Exists("member_invite:token:"+previous) {
		t.Fatal("old link not revoked")
	}
	check := func(token string) object {
		return d.json("", "GET", "/console/api/activate/check?token="+token, nil, 200)
	}
	if check(previous)["is_valid"] != false || check(token)["data"].(object)["requires_setup"] != true {
		t.Fatal("wrong active link")
	}
	d.start("worker")
	select {
	case m := <-delivered:
		if len(m.To) != 1 || m.To[0] != email || !strings.Contains(m.HTML, d.URL+"/activate?token="+token) || strings.Contains(m.HTML, previous) {
			t.Fatal("wrong invitation mail")
		}
	case <-time.After(12 * time.Second):
		t.Fatal("worker did not deliver invite")
	}
	d.await("drain account mail", func() bool { return !d.cache.Exists("go:account_mail:due") })
	if len(delivered) != 0 {
		t.Fatal("superseded link delivered")
	}
	activation := object{"token": token, "name": "Guest", "interface_language": "zh-Hans", "timezone": "Asia/Shanghai"}
	d.JSON("POST", "activate", activation, 403)
	d.json("", "POST", "/console/api/activate", activation, 200)
	if check(token)["is_valid"] != false {
		t.Fatal("used link remains valid")
	}
	if list := d.JSON("GET", pending, nil, 200)["invitations"].([]any); len(list) != 0 {
		t.Fatal(list)
	}
	if member := d.json(read, "GET", path+"?limit=1", nil, 200)["data"].([]any)[0].(object); member["id"] != id || member["role"] != "editor" {
		t.Fatal(member)
	}
	d.json(write, "POST", path, invite, 400)
	outcome := d.JSON("POST", console, object{"emails": []string{email}, "role": "normal"}, 201)["invitation_results"].([]any)
	if outcome[0].(object)["status"] != "already_member" {
		t.Fatal(outcome)
	}
}
