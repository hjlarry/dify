package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestSpaceCreation(t *testing.T) {
	const model = `{"pluginId":"vendor/models","provider":"provider","model":"test"}`
	const retrieval = `{"default_mode":"fast","topK":"10.0","reasoning_model":` + model + `,"rerank":{"enabled":"true","model":` + model + `},"score_threshold":{"enabled":false}}`
	const profile = `"embedding":` + model + `,"retrieval":` + retrieval
	const member = `{"role":"viewer","account_id":"id"}`
	const web = `"initial_source":{"kind":"website_crawl","root_url":"https://Example.COM","name":"文档","provider":"provider","crawl_options":{},"parameters":{"customKey":null},"selection":[{"source_url":" HTTPS://u@EXAMPLE.COM:443/中文/%ac///?k=v#tail "}] }`
	parse := func(fragment string) (domain.SpaceCreation, domain.Object, error) {
		t.Helper()
		var v domain.Object
		dec := json.NewDecoder(strings.NewReader(`{"name":"文档","slug":"test",` + fragment + `}`))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
		created, err := ParseSpaceCreation(v)
		return created, created.Initial, err
	}
	c, input, err := parse(profile + "," + web)
	if err != nil {
		t.Fatal(err)
	}
	if c.Visibility != "only_me" || c.Request.Model["pluginId"] != "vendor/models" || c.Request.Profile["topK"] != 10 || c.Request.Profile["scoreThreshold"].(domain.Object)["stage"] != "mode-final" {
		t.Fatal(c)
	}
	if input["selection"].([]any)[0].(domain.Object)["canonical_url"] != "https://example.com/中文/%ac?k=v" || input["datasource"] != "crawl" || input["sync_policy"] != "daily" {
		t.Fatal(input)
	}
	if _, ok := input["parameters"].(domain.Object)["customKey"]; !ok {
		t.Fatal(input)
	}
	fp, err := sourceFingerprint(input)
	if err != nil {
		t.Fatal(err)
	}
	withFP := strings.Replace(web, `"provider":"provider"`, `"provider":"provider","previewConfigurationFingerprint":"`+fp+`"`, 1)
	if _, _, err := parse(withFP); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		`"icon":"../file"`, `"slug_extra":"test"`, `"visibility":"partial_members"`, `"members":[` + member + `]`,
		`"visibility":"partial_members","members":[` + member + `,` + member + `]`,
		`"retrieval":` + retrieval,
		strings.Replace(profile, `"enabled":"true"`, `"enabled":"false"`, 1),
		strings.Replace(profile, `"enabled":false`, `"enabled":true`, 1),
		strings.Replace(profile, `"topK":`, `"top_k":1,"topK":`, 1),
		strings.Replace(web, `"crawl_options"`, `"sync_policy":"custom","crawl_options"`, 1),
		strings.Replace(web, `"kind":"website_crawl"`, `"kind":"online_document"`, 1),
		strings.Replace(withFP, `"customKey"`, `"newKey"`, 1),
	} {
		if _, _, err := parse(invalid); err != domain.ErrProductRequest {
			t.Error(invalid, err)
		}
	}
}

type creationRoles struct {
	commercial.CommunityPorts
	checks []string
	deny   string
}

func (r *creationRoles) CheckAccess(_ context.Context, tenant, account, scene, kind, id string) (bool, error) {
	request := scene + "/" + kind
	r.checks = append(r.checks, request)
	return tenant == "t" && account == "a" && id == "" && request != r.deny, nil
}

type creationStore struct{ initialAccess }

func (creationStore) Access(context.Context, domain.Scope) error { return nil }
func (creationStore) CreateSpace(_ context.Context, a domain.Scope, c domain.SpaceCreation) (domain.SpaceCreated, error) {
	return domain.SpaceCreated{State: c.Visibility}, nil
}

func TestSpaceCreationRBAC(t *testing.T) {
	svc, _, _ := productService(t)
	svc.Store = creationStore{}
	role := &creationRoles{}
	svc.Auth.Enterprise = role
	ctx := identity.WithConsole(t.Context(), identity.ConsoleSubject{AccountID: "a", Workspace: identity.Workspace{ID: "t", Role: "normal"}})
	create := func(vis string) error {
		a, err := svc.Console(ctx, "", "dataset_create_and_management", false)
		if err != nil {
			return err
		}
		_, err = svc.CreateProductSpace(ctx, a, domain.Object{"name": "Test", "slug": "test", "visibility": vis})
		return err
	}
	if err := create("only_me"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal(err)
	}
	svc.Auth.Config.RBACEnabled = true
	points := []string{"dataset_create_and_management/", "dataset_create_and_management/dataset", "dataset_access_config/dataset"}
	for n, deny := range points {
		role.checks, role.deny = nil, deny
		if err := create("all_team_members"); err == nil || !slices.Equal(role.checks, points[:n+1]) {
			t.Fatal(err, role.checks)
		}
	}
	role.checks = nil
	if err := create("only_me"); err != nil || !slices.Equal(role.checks, points[:2]) {
		t.Fatal(err, role.checks)
	}
	role.checks, role.deny = nil, ""
	if err := create("all_team_members"); err != nil || !slices.Equal(role.checks, points) {
		t.Fatal(err, role.checks)
	}
}
