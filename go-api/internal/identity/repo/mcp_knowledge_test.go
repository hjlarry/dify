package repo

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func TestMCPKnowledgeSelectionTx(t *testing.T) {
	s, setup := mcpGrantFixture(t)
	ctx := t.Context()
	account, tenant := setup.Code.AccountID, *setup.Code.TenantID
	a, b := uuid.NewString(), uuid.NewString()
	g := domain.KnowledgeGrant{MCPConnection: domain.MCPConnection{ID: setup.GrantID, Workspace: tenant, Name: "test"}, Account: account, Hint: "abcd", Controls: []string{a, a}}
	digest := testSecrets().AccessDigest
	// A duplicate selection fails on the final statement. Retry with the
	// identical grant id and digest to verify that neither leaked.
	if err := s.CreateKnowledgeToken(ctx, g, digest); err == nil {
		t.Fatal("duplicate")
	}
	g.Controls = []string{a}
	if err := s.CreateKnowledgeToken(ctx, g, digest); err != nil {
		t.Fatal(err)
	}
	token, err := s.OAuthBearer(ctx, domain.OAuthCredential{Resource: domain.KnowledgeResource, AllowGrants: true, Digest: digest})
	if err != nil || token.Client != "knowledge-agent" || token.ExpiresAt.Year() != 2999 || token.Tenant != tenant {
		t.Fatal(token, err)
	}
	if err := s.SetKnowledgeSelection(ctx, tenant, account, g.ID, []string{b, b}); err == nil {
		t.Fatal("duplicate replacement")
	}
	if err := s.SetKnowledgeSelection(ctx, tenant, uuid.NewString(), g.ID, []string{b}); err == nil {
		t.Fatal("wrong owner")
	}
	if err := s.SetKnowledgeSelection(ctx, uuid.NewString(), account, g.ID, []string{b}); !errors.Is(err, domain.ErrKnowledgeGrant) {
		t.Fatal(err)
	}
	check := func(id string) {
		t.Helper()
		for _, who := range []string{"", account} {
			grants, err := s.KnowledgeGrants(ctx, tenant, who)
			if err != nil || len(grants) != 1 || grants[0].Hint != "abcd" || grants[0].Kind != "personal" || grants[0].ExpiresAt != nil || grants[0].LastUsedAt == nil || !slices.Equal(grants[0].Controls, []string{id}) {
				t.Fatal(grants, err)
			}
		}
	}
	check(a)
	if err := s.SetKnowledgeSelection(ctx, tenant, account, g.ID, []string{b}); err != nil {
		t.Fatal(err)
	}
	check(b)
	if err := s.SetKnowledgeAgentAccess(ctx, tenant, account, false); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateKnowledgeToken(ctx, g, testSecrets().AccessDigest); !errors.Is(err, domain.ErrKnowledgeAccessOff) {
		t.Fatal(err)
	}
}
