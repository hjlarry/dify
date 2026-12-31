package domain

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
)

func TestSpaceLocalAuthority(t *testing.T) {
	full, _ := (commercial.CommunityPorts{}).KnowledgeSpacePermissions(t.Context(), "t", "a", []string{"s"})
	for role, want := range map[string][]commercial.SpacePermission{
		"owner":  full["s"],
		"editor": {commercial.SpaceRead, commercial.SpaceEdit, commercial.SpaceWriteDocument, commercial.SpaceQuery},
		"viewer": {commercial.SpaceRead, commercial.SpaceQuery},
		"":       {}, "admin": {},
	} {
		if got := SpacePermissions(role, full["s"]); !slices.Equal(got, want) {
			t.Fatalf("%s: %v", role, got)
		}
		for _, requested := range full["s"] {
			for mask := 0; mask < (1 << len(full["s"])); mask++ {
				a := SpaceSubject{}
				for i, p := range full["s"] {
					if mask&(1<<i) != 0 {
						a.Permissions = append(a.Permissions, p)
					}
				}
				allowed := func(p commercial.SpacePermission) bool {
					return slices.Contains(a.Permissions, p) && slices.Contains(want, p)
				}
				var expected error
				if !allowed(requested) {
					expected = ErrProductSpace
					if allowed(commercial.SpaceRead) {
						expected = ErrProductAccess
					}
				}
				if err := a.Authorize(role, requested); !errors.Is(err, expected) {
					t.Fatalf("%s %s %d %v", role, requested, mask, err)
				}
			}
		}
	}
}

func TestSpaceExternalChange(t *testing.T) {
	yes, no := true, false
	channels := func(n int) SpaceChannels {
		return SpaceChannels{Service: n&1 != 0, Agent: n&2 != 0, Workflow: n&4 != 0, MCP: n&8 != 0}
	}
	for i := range 32 {
		p := SpaceExternalAccess{SpaceChannels: channels(i), Personal: i&16 != 0, Revision: 8}
		for j := range 16 {
			for _, v := range []*bool{nil, &no, &yes} {
				next, disabled := p.Apply(SpaceExternalChange{SpaceChannels: channels(j), Personal: v})
				bumped := int64(0)
				if i&15 != j || v != nil && *v != p.Personal {
					bumped++
				}
				if next.Revision != 8+bumped || next.SpaceChannels != channels(j) || v == nil && next.Personal != p.Personal || v != nil && next.Personal != *v {
					t.Fatal(p, next)
				}
				for bit, name := range []string{"service", "agent", "workflow", "mcp"} {
					if slices.Contains(disabled, name) != ((i&^j)&(1<<bit) != 0) {
						t.Fatal(i, j, disabled)
					}
				}
			}
		}
	}
}

// spec: knowledge-space-settings/too-many-members-in-one-request
func TestSpaceMemberValidation(t *testing.T) {
	owner := uuid.NewString()
	members := make([]SpaceMember, 1001)
	for i := range members {
		members[i] = SpaceMember{Account: uuid.NewString(), Role: "viewer"}
	}
	if err := ValidateMembers(owner, members[:1000]); err != nil {
		t.Fatal(err)
	}
	if err := ValidateMembers(owner, members); !errors.Is(err, ErrProductRequest) {
		t.Fatal(err)
	}
	m := SpaceMember{Account: uuid.NewString(), Role: "owner"}
	if err := ValidateMembers(owner, []SpaceMember{m}); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]SpaceMember{{m, m}, {{Account: owner, Role: "owner"}}, {{Account: "bad", Role: "viewer"}}, {{Account: m.Account, Role: "admin"}}} {
		if !errors.Is(ValidateMembers(owner, invalid), ErrProductRequest) {
			t.Fatal(invalid)
		}
	}
}

// spec: knowledge-spaces/members-that-cannot-be-accepted
func TestSpaceCreationMemberLimit(t *testing.T) {
	members := make([]string, 1001)
	for i := range members {
		members[i] = uuid.NewString()
	}
	tenant, owner := uuid.NewString(), uuid.NewString()
	c := SpaceCreation{Visibility: "partial_members", Members: members[:1000]}
	if err := c.Prepare(tenant, owner); err != nil {
		t.Fatal(err)
	}
	c.Members = members
	if err := c.Prepare(tenant, owner); !errors.Is(err, ErrProductRequest) {
		t.Fatal(err)
	}
}
