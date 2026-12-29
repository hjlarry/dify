package transport_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOwnerTransferCutover(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	f.auth.Config.TransferTTL = 5 * time.Minute
	f.auth.Config.TransferLockout = time.Hour
	identity := payload(f.expect("GET", "/identity", "", jar, 200))
	tenant, owner := identity["tenant"].(string), identity["account"].(string)
	old, err := f.auth.Accounts.Profile(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	member := uuid.NewString()
	pgtest.Exec(t, f.db, "INSERT INTO accounts(id,email,name,status) VALUES($1,'other@example.org','Other','active')", member)
	pgtest.Exec(t, f.db, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'admin')", tenant, member)
	base := "/console/api/workspaces/current/members/"
	check, transfer := base+"owner-transfer-check", base+member+"/owner-transfer"
	key := "isolated:owner_transfer:token:"
	install := func(token string, account any, email, workspace string) {
		t.Helper()
		data := map[string]any{"token_type": "owner_transfer", "account_id": account, "email": email, "code": "001234"}
		if workspace != "" {
			data["workspace_id"] = workspace
		}
		raw, _ := json.Marshal(data)
		if err := f.redis.Set(key+token, string(raw)); err != nil {
			t.Fatal(err)
		}
		f.redis.SetTTL(key+token, time.Minute)
	}
	send := func(token string, want int) {
		t.Helper()
		f.expect("POST", transfer, fmt.Sprintf(`{"token":%q}`, token), jar, want)
	}
	install("not-verified", owner, old.Email, "")
	send("not-verified", 400)
	install("wrong-workspace", nil, old.Email, uuid.NewString())
	send("wrong-workspace", 400)
	install("wrong-email", nil, "other@example.org", "")
	send("wrong-email", 400)
	for range 6 {
		f.expect("POST", check, `{"token":"not-verified","code":"bad"}`, jar, 400)
	}
	f.expect("POST", check, `{"token":"not-verified","code":"001234"}`, jar, 429)
	f.redis.FastForward(2 * time.Hour)
	send("wrong-email", 400)
	install("prior-verification", nil, old.Email, "")
	send("prior-verification", 200)
	if f.redis.Exists(key + "prior-verification") {
		t.Fatal("proof not consumed")
	}
	if m, err := f.auth.Accounts.MemberTarget(t.Context(), tenant, member, owner); err != nil || m.Role != "normal" || m.ActorRole != "owner" {
		t.Fatal(m, err)
	}
}
