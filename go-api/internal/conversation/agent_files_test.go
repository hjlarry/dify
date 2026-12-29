package conversation_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestAgentFileOwner(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	resolve := func(o domain.FileOwner, provision bool, want error) domain.FileOwner {
		t.Helper()
		actual, err := h.s.Store.FileOwner(ctx, o, provision)
		if !errors.Is(err, want) {
			t.Fatal(err, want)
		}
		return actual
	}
	actor := domain.FileOwner{Tenant: h.c.Tenant, User: h.req.User, Role: "end-user"}
	if resolve(actor, true, nil) != actor {
		t.Fatal("end-user id not retained")
	}
	actor.User = h.req.Session
	user := resolve(actor, true, nil)
	if user.User != h.req.User {
		t.Fatal(user)
	}
	actor.Conversation = uuid.NewString()
	resolve(actor, true, domain.ErrFileUser)
	actor.Conversation = ""
	actor.User = ""
	actor.Role = ""
	anonymous := resolve(actor, true, nil)
	if anonymous.User == "" || resolve(actor, true, nil) != anonymous || h.count("end_users") != 2 {
		t.Fatal(anonymous)
	}
	actor.User = uuid.NewString()
	ids := make(chan string, 8)
	for range cap(ids) {
		go func() {
			o, err := h.s.Store.FileOwner(ctx, actor, true)
			if err != nil {
				t.Error(err)
			}
			ids <- o.User
		}()
	}
	for range cap(ids) {
		if id := <-ids; id == actor.User || id != resolve(actor, true, nil).User {
			t.Fatal(id)
		}
	}
	if h.count("end_users") != 3 {
		t.Fatal("duplicate session")
	}
	account := domain.FileOwner{Tenant: h.c.Tenant, User: h.c.Account, Role: "account"}
	resolve(account, true, nil)
	nope := account
	nope.Tenant = uuid.NewString()
	resolve(nope, false, domain.ErrFileTenant)
	nope = account
	nope.User = uuid.NewString()
	resolve(nope, false, domain.ErrFileUser)
	file := knowledge.Upload{ID: uuid.NewString(), Actor: account.User, Tenant: account.Tenant, Name: "r.txt", Media: "text/plain", Size: 4, Key: "tools/test"}
	if err := h.s.Store.SaveGrantedFile(ctx, account, file); err != nil {
		t.Fatal(err)
	}
	h.exec("DELETE FROM tenant_account_joins WHERE tenant_id=$1 AND account_id=$2", account.Tenant, account.User)
	file.ID = uuid.NewString()
	if err := h.s.Store.SaveGrantedFile(ctx, account, file); !errors.Is(err, domain.ErrFileGrant) || h.count("tool_files") != 1 {
		t.Fatal(err)
	}
}
