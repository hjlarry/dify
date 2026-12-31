package repo_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestProviderCredentialState(t *testing.T) {
	ctx := t.Context()
	store := &repo.Store{Pool: pgtest.Open(t)}
	owner := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	other := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	id, _ := domain.ParseID("openai")
	base := domain.Target{Provider: id}
	named := domain.Target{Provider: id, Model: "my-model", Type: "llm"}
	read := func(s domain.Scope) domain.Configuration {
		t.Helper()
		c, err := store.Read(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	edit := func(e domain.Edit) string {
		t.Helper()
		got, err := store.Edit(ctx, owner, e)
		if err != nil {
			t.Fatal(e.Action, err)
		}
		return got
	}
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			if _, err := store.Edit(ctx, owner, domain.Edit{Action: domain.Create, Target: base, Encrypted: fmt.Sprintf("enc:%d", i)}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	config := read(owner)
	list := config.Saved[base]
	if len(list) != 10 || len(read(other).Saved) != 0 || config.Preferred[id] != "custom" {
		t.Fatal(len(list))
	}
	seen := map[string]bool{}
	for _, k := range list {
		seen[k.Name] = true
	}
	for i := 1; i <= 10; i++ {
		if !seen[fmt.Sprintf("API KEY %d", i)] {
			t.Fatal("missing sequential credential name", i)
		}
	}
	first, ok := config.Active(base)
	if !ok || first.Name != "API KEY 1" {
		t.Fatal("concurrent creation replaced the first credential")
	}
	if _, err := store.Edit(ctx, owner, domain.Edit{Action: domain.Create, Target: base, Name: first.Name, Encrypted: "enc"}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	update := domain.Edit{Action: domain.Update, Target: base, ID: first.ID, Previous: first.Encrypted, Encrypted: "new", Name: "Primary"}
	edit(update)
	if _, err := store.Edit(ctx, owner, update); !errors.Is(err, domain.ErrCredentialChanged) {
		t.Fatal("stale validation overwrote newer credentials", err)
	}
	if _, err := store.Edit(ctx, other, domain.Edit{Action: domain.Remove, Target: base, ID: first.ID}); !errors.Is(err, domain.ErrCredentialMissing) {
		t.Fatal("cross-tenant credential removal", err)
	}
	saved, ok := read(owner).Runtime(named)
	if !ok || saved.Name != "Primary" || saved.Encrypted != "new" {
		t.Fatal("provider fallback failed")
	}
	second := ""
	for _, k := range list {
		if k.ID != first.ID {
			second = k.ID
			break
		}
	}
	edit(domain.Edit{Action: domain.Activate, Target: base, ID: second})
	if k, _ := read(owner).Active(base); k.ID != second {
		t.Fatal("activation")
	}
	edit(domain.Edit{Action: domain.Remove, Target: base, ID: second})
	if _, ok := read(owner).Active(base); ok || read(owner).Preferred[id] != "system" {
		t.Fatal("unexpected fallback")
	}
	edit(domain.Edit{Action: domain.Activate, Target: base, ID: first.ID})
	m := edit(domain.Edit{Action: domain.Create, Target: named, Encrypted: "model-enc"})
	if k, ok := read(owner).Runtime(named); !ok || k.ID != m {
		t.Fatal("model-specific key ignored")
	}
	wrong := named
	wrong.Model = "other"
	if _, err := store.Edit(ctx, owner, domain.Edit{Action: domain.Activate, Target: wrong, ID: m}); !errors.Is(err, domain.ErrCredentialMissing) {
		t.Fatal("cross-model edit")
	}
	edit(domain.Edit{Action: domain.RemoveModel, Target: named})
	detached := read(owner)
	if _, ok := detached.Active(named); ok || len(detached.Saved[named]) != 1 {
		t.Fatal("model removal deleted reusable key")
	}
	edit(domain.Edit{Action: domain.AddModel, Target: named, ID: m})
	if err := store.SetEnabled(ctx, owner, named, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := read(owner).Runtime(named); ok {
		t.Fatal("disabled model used fallback")
	}
	if err := store.SetEnabled(ctx, owner, named, true); err != nil {
		t.Fatal(err)
	}
	embed := domain.Target{Provider: id, Model: "vector", Type: "text-embedding"}
	if err := store.ReplaceDefaults(ctx, owner, []domain.Target{named, embed}); err != nil {
		t.Fatal(err)
	}
	updated := named
	updated.Model = "next"
	if err := store.SetDefault(ctx, owner, updated); err != nil {
		t.Fatal(err)
	}
	if err := store.SetDefault(ctx, owner, base); err == nil {
		t.Fatal("accepted invalid model")
	}
	if got := read(owner).Defaults; len(got) != 2 || got["llm"] != updated || got[embed.Type] != embed {
		t.Fatal(got)
	}
	if err := store.ReplaceDefaults(ctx, owner, []domain.Target{named, wrong}); err == nil || len(read(owner).Defaults) != 2 {
		t.Fatal("partial default replacement")
	}
	if err := store.ReplaceDefaults(ctx, owner, []domain.Target{named}); err != nil || len(read(owner).Defaults) != 1 || read(owner).Defaults["llm"] != named {
		t.Fatal(err)
	}
	if err := store.ReplaceDefaults(ctx, owner, nil); err != nil || len(read(owner).Defaults) != 0 {
		t.Fatal("clear defaults")
	}
	done := make(chan error, 2)
	go func() { done <- store.SetDefault(ctx, owner, named) }()
	go func() { done <- store.SetDefault(ctx, owner, embed) }()
	if a, b := <-done, <-done; a != nil || b != nil {
		t.Fatal(a, b)
	}
	if got := read(owner).Defaults; len(got) != 2 || got["llm"] != named || got[embed.Type] != embed || len(read(other).Defaults) != 0 {
		t.Fatal(got)
	}
}

func TestLegacyAndPrivateProviderBindings(t *testing.T) {
	store := &repo.Store{Pool: pgtest.Open(t)}
	ctx := t.Context()
	a := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	b := domain.Scope{Tenant: a.Tenant, Account: uuid.NewString()}
	provider, _ := domain.ParseID("langgenius/openai/openai")
	base := domain.Target{Provider: provider}
	model := domain.Target{Provider: provider, Model: "first", Type: "llm"}
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, store.Pool, query, args...) }
	get := func(s domain.Scope) domain.Configuration {
		t.Helper()
		c, err := store.Read(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	key := uuid.NewString()
	exec(`INSERT INTO provider_model_credentials(id,tenant_id,provider_name,model_name,model_type,credential_name,encrypted_config)
	VALUES($1,$2,'openai','first','text-generation','original','legacy')`, key, a.Tenant)
	exec(`INSERT INTO provider_models(tenant_id,provider_name,model_name,model_type,credential_id,is_valid) VALUES($1,'openai','first','text-generation',$2,true)`, a.Tenant, key)
	if k, ok := get(a).Runtime(model); !ok || k.ID != key || k.Encrypted != "legacy" {
		t.Fatal("legacy provider or model name lost")
	}
	private, shared := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO provider_credentials(id,tenant_id,provider_name,credential_name,encrypted_config,user_id,visibility)
 VALUES($1,$2,'openai','private','key1',$3,'partial_members'),($4,$2,'openai','shared','key2',$3,'all_team_members')`, private, a.Tenant, a.Account, shared)
	exec(`INSERT INTO providers(tenant_id,provider_name,credential_id,is_valid) VALUES($1,'openai',$2,true)`, a.Tenant, private)
	if len(get(a).Saved[base]) != 2 || len(get(b).Saved[base]) != 1 {
		t.Fatal("wrong visibility")
	}
	if _, ok := get(b).Active(base); ok {
		t.Fatal("invisible active credential")
	}
	if _, err := store.Edit(ctx, b, domain.Edit{Action: domain.Remove, Target: base, ID: shared}); err != nil {
		t.Fatal(err)
	}
	if k, ok := get(a).Active(base); !ok || k.ID != private {
		t.Fatal("lost another member's private binding")
	}
	exec(`INSERT INTO credential_permissions(tenant_id,credential_id,account_id,credential_type) VALUES($1,$2,$3,'provider_credential')`, a.Tenant, private, b.Account)
	if k, ok := get(b).Active(base); !ok || k.ID != private {
		t.Fatal("credential grant ignored")
	}
	exec("UPDATE credential_permissions SET has_permission=false WHERE tenant_id=$1", a.Tenant)
	if _, ok := get(b).Active(base); ok {
		t.Fatal("revoked credential still resolved")
	}
}

// spec: credential-management/ee-activate-the-first-assigned-custom-model-credential
// spec: credential-management/ee-activate-the-first-assigned-provider-credential
// spec: credential-management/ee-reject-activation-using-a-credential-from-another-workspace
func TestEnterpriseActivation(t *testing.T) {
	ctx := t.Context()
	s := &repo.Store{Pool: pgtest.Open(t)}
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, query, args...) }
	tenant, owner, providerID, modelID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	provider, _ := domain.ParseID("openai")
	base := domain.Target{Provider: provider}
	model := domain.Target{Provider: provider, Type: "llm", Model: "alpha"}
	exec(`INSERT INTO provider_credentials(id,tenant_id,provider_name,credential_name,encrypted_config,user_id,visibility)
 VALUES($1,$2,'openai','private','{}',$3,'partial_members')`, providerID, tenant, owner)
	exec(`INSERT INTO provider_model_credentials(id,tenant_id,provider_name,model_name,model_type,credential_name,encrypted_config)
 VALUES($1,$2,'openai','alpha','text-generation','A','{}')`, modelID, tenant)
	if _, err := s.Edit(ctx, domain.Scope{Tenant: tenant, Account: owner}, domain.Edit{Action: domain.Activate, Target: base, ID: providerID}); !errors.Is(err, domain.ErrMissing) {
		t.Fatal("console initialized a new binding", err)
	}
	for _, test := range []struct {
		tenant string
		t      domain.Target
		id     string
	}{
		{uuid.NewString(), base, providerID}, {tenant, base, modelID}, {tenant, model, providerID},
		{tenant, domain.Target{Provider: provider, Type: "tts", Model: "alpha"}, modelID},
		{tenant, domain.Target{Provider: provider, Type: "llm", Model: "beta"}, modelID},
	} {
		if err := s.ActivateForEnterprise(ctx, test.tenant, test.t, test.id); !errors.Is(err, domain.ErrCredentialMissing) {
			t.Fatal(test, err)
		}
	}
	var group sync.WaitGroup
	for range 8 {
		for target, id := range map[domain.Target]string{base: providerID, model: modelID} {
			group.Go(func() {
				if err := s.ActivateForEnterprise(ctx, tenant, target, id); err != nil {
					t.Error(err)
				}
			})
		}
	}
	group.Wait()
	exec("UPDATE providers SET is_valid=false,credential_id=NULL")
	exec("UPDATE provider_models SET is_valid=false,credential_id=NULL")
	for target, id := range map[domain.Target]string{base: providerID, model: modelID} {
		if err := s.ActivateForEnterprise(ctx, tenant, target, id); err != nil {
			t.Fatal(err)
		}
	}
	state, err := s.Read(ctx, domain.Scope{Tenant: tenant, Account: uuid.NewString()})
	if err != nil || len(state.Saved[base]) != 0 || !state.Custom[base].Valid || state.Custom[base].CredentialID != providerID || state.Preferred[provider] != "custom" || !state.Custom[model].Valid || state.Custom[model].CredentialID != modelID {
		t.Fatal("binding or visibility", err)
	}
	var ok bool
	if err := s.Pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM providers)=1 AND (SELECT count(*) FROM provider_models)=1").Scan(&ok); err != nil || !ok {
		t.Fatal("duplicate bindings", err)
	}
}

func TestEnterpriseCredentialScope(t *testing.T) {
	ctx := t.Context()
	s := &repo.Store{Pool: pgtest.Open(t)}
	tenant, other, a, b := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	p, _ := domain.ParseID("demo")
	wrong, _ := domain.ParseID("elsewhere")
	pgtest.Exec(t, s.Pool, `INSERT INTO provider_credentials(id,tenant_id,provider_name,credential_name,encrypted_config,visibility)
 VALUES($1,$2,'demo','private','sealed','partial_members')`, a, tenant)
	pgtest.Exec(t, s.Pool, `INSERT INTO tool_builtin_providers(id,tenant_id,user_id,provider,credential_type,encrypted_credentials)
 VALUES($1,$2,gen_random_uuid(),$3,'api-key','tool-sealed')`, b, tenant, p.String())
	if value, err := s.RuntimeProviderCredential(ctx, tenant, p, a); err != nil || value != "sealed" {
		t.Fatal(err)
	}
	if row, err := s.RuntimeBuiltinCredential(ctx, tenant, p.String(), b); err != nil || row.Kind != "api-key" || row.Sealed != "tool-sealed" {
		t.Fatal(err)
	}
	for _, sc := range []struct {
		tenant   string
		p        domain.ID
		one, two string
	}{
		{other, p, a, b}, {tenant, wrong, a, b}, {tenant, p, b, a},
	} {
		if _, err := s.RuntimeProviderCredential(ctx, sc.tenant, sc.p, sc.one); !errors.Is(err, domain.ErrCredentialMissing) {
			t.Fatal(err)
		}
		if _, err := s.RuntimeBuiltinCredential(ctx, sc.tenant, sc.p.String(), sc.two); !errors.Is(err, domain.ErrCredentialMissing) {
			t.Fatal(err)
		}
	}
	if _, err := s.RuntimeBuiltinCredential(ctx, tenant, "demo", b); !errors.Is(err, domain.ErrCredentialMissing) {
		t.Fatal("tool provider did not match literally", err)
	}
}
