package transport_test

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

type creationAccess struct {
	commercial.CommunityPorts
	target            commercial.AccessTarget
	creator, resource string
	automatic         bool
}

func (c *creationAccess) SyncCreator(_ context.Context, tenant, actor, kind, id string) error {
	c.creator = actor
	c.resource = id
	return nil
}
func (c *creationAccess) ResourceWhitelist(_ context.Context, target commercial.AccessTarget, value *bool) (commercial.ResourceWhitelist, error) {
	if value == nil || target.Resource != c.resource || target.Actor != c.creator {
		return commercial.ResourceWhitelist{}, errors.New("unbound creator")
	}
	c.automatic = *value
	c.target = target
	return commercial.ResourceWhitelist{Automatic: *value}, nil
}

func TestAppCreationAccess(t *testing.T) {
	for _, auto := range []bool{false, true} {
		f := setup(t)
		access := &creationAccess{}
		f.auth.Enterprise = access
		f.auth.Config.RBACEnabled = true
		f.auth.Config.RBACAppAutoInclude = auto
		item := f.call("POST", "/apps", `{"name":"Protected","mode":"workflow"}`, 201)
		id := item["id"].(string)
		want := commercial.AccessTarget{Tenant: f.tenant, Actor: f.account, Kind: "app", Resource: id}
		if access.target != want || access.automatic != auto {
			t.Fatal(access)
		}
		j, ok, err := f.auth.Sessions.ClaimAccessSync(t.Context())
		if err != nil || ok != auto || ok && (j.Tenant != f.tenant || j.Resource != id || j.Kind != "app" || j.Actor != f.account) {
			t.Fatal(j, ok, err)
		}
	}
}
