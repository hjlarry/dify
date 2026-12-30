package usecase_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

type grantStore struct {
	domain.SpaceIssuance
	revision domain.SpaceRevision
}

func (g *grantStore) IssueSpace(ctx context.Context, a domain.SpaceAccess, sign domain.SignSpace) (domain.SpaceGrant, error) {
	v, err := sign(g.revision)
	g.SpaceIssuance = v
	return v.Grant, err
}
func testIssuer(t *testing.T) (usecase.SpaceIssuer, *grantStore, domain.SpaceAccess) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := crypto.NewRS256Signer("test", pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), "")
	if err != nil {
		t.Fatal(err)
	}
	store := &grantStore{revision: domain.SpaceRevision{Space: uuid.NewString(), Membership: 10, ACL: 3, External: 1, Policy: 2}}
	issuer := usecase.SpaceIssuer{Store: store, Key: signer, Issuer: "dify-control-plane", Audience: "knowledge-fs", TTL: 60}
	p := domain.SpacePrincipal{Caller: domain.Caller{Tenant: uuid.NewString(), App: uuid.NewString(), User: uuid.NewString(), Role: "end-user"}, Channel: "agent"}
	return issuer, store, domain.SpaceAccess{SpacePrincipal: p, Control: uuid.NewString(), Operation: "retrieveEvidence"}
}

func TestAgentSpaceIssuance(t *testing.T) {
	issuer, store, a := testIssuer(t)
	ctx := t.Context()
	first, err := issuer.Issue(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.Split(first.Token, ".")[1])
	var claims domain.Object
	if err != nil || json.Unmarshal(raw, &claims) != nil {
		t.Fatal("invalid claims")
	}
	if claims["action"] != "queries.retrieval_test" || claims["actor"] != "dify-app:"+a.App || claims["azp"] != "dify-agent" || claims["exp"].(float64)-claims["iat"].(float64) != 60 || claims["resource"].(domain.Object)["id"] != store.revision.Space {
		t.Fatal("incorrect scope")
	}
	for _, data := range [][]byte{store.Audit, store.Reservation} {
		if bytes.Contains(data, []byte(claims["jti"].(string))) || bytes.Contains(data, []byte(first.Token)) || !bytes.Contains(data, []byte("runRetrievalTest")) {
			t.Fatal("unsafe audit data")
		}
	}
	if len(store.Hash) != 71 || !strings.HasPrefix(store.Hash, "sha256:") {
		t.Fatal("missing JTI digest")
	}
	a.Operation, a.Resource = "getDocumentMultimodalAsset", "doc"
	second, err := issuer.Issue(ctx, a)
	if err != nil || first.Fingerprint != second.Fingerprint || first.Trace == second.Trace {
		t.Fatal("unexpected fingerprint")
	}
	store.revision.ACL++
	third, err := issuer.Issue(ctx, a)
	if err != nil || first.Fingerprint == third.Fingerprint {
		t.Fatal("revocation not reflected")
	}
	a.Channel, a.Role = "interactive", "account"
	if _, err = issuer.Issue(ctx, a); err == nil {
		t.Fatal("missing preview authorizer")
	}
	issuer.Preview = func(_ context.Context, _ domain.SpaceAccess, query bool) (bool, error) { return !query, nil }
	if _, err = issuer.Issue(ctx, a); err != nil {
		t.Fatal(err)
	}
	a.Operation, a.Resource = "retrieveEvidence", ""
	if _, err = issuer.Issue(ctx, a); err == nil {
		t.Fatal("missing query permission")
	}
	a.Channel = "workflow"
	a.Operation = "removeDocument"
	if _, err = issuer.Issue(ctx, a); err == nil {
		t.Fatal("unregistered operation")
	}
	a.Operation = "retrieveEvidence"
	issuer.TTL = 61
	if _, err = issuer.Issue(ctx, a); err == nil {
		t.Fatal("unbounded TTL")
	}
}

func (g *grantStore) AuditLifecycle(ctx context.Context, scope domain.LifecycleScope, hash string, summary []byte) error {
	if g.revision.ACL < 0 {
		return domain.ErrSpaceDenied
	}
	g.Hash, g.Audit = hash, summary
	return nil
}

func TestSpaceLifecycleIssuer(t *testing.T) {
	issuer, store, a := testIssuer(t)
	ctx := t.Context()
	scope := domain.LifecycleScope{Tenant: a.Tenant, Control: a.Control}
	for _, op := range []string{domain.ListRemoteSpaces, domain.FreezeWorkspace, domain.ActivateWorkspace, domain.ProvisionSpace, domain.DeleteRemoteSpace, domain.RevokeSpaceGrant} {
		scope.Operation, scope.Trace, scope.Remote = op, uuid.NewString(), ""
		resource, remote := "namespace", scope.Tenant
		switch op {
		case domain.FreezeWorkspace, domain.ActivateWorkspace:
			scope.Trace = "sha256:" + strings.Repeat("a", 64)
		case domain.DeleteRemoteSpace, domain.RevokeSpaceGrant:
			scope.Remote = uuid.NewString()
			resource, remote = "knowledge_space", scope.Remote
		}
		token, err := issuer.IssueLifecycle(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		var claims, audit domain.Object
		data, err := base64.RawURLEncoding.DecodeString(strings.Split(token, ".")[1])
		if err != nil || json.Unmarshal(data, &claims) != nil || json.Unmarshal(store.Audit, &audit) != nil {
			t.Fatal("bad worker claim")
		}
		ref := claims["resource"].(domain.Object)
		if claims["caller_kind"] != "internal_worker" || claims["actor"] != "dify-worker:knowledge-fs-lifecycle" || claims["azp"] != "dify-worker" || claims["grant_id"] != scope.Trace || claims["trace_id"] != scope.Trace || ref["type"] != resource || ref["id"] != remote || audit["operation_id"] != op || audit["trace_id"] != nil || !strings.HasPrefix(store.Hash, "sha256:") || bytes.Contains(store.Audit, []byte(claims["jti"].(string))) {
			t.Fatalf("invalid worker binding for %s", op)
		}
		again, err := issuer.IssueLifecycle(ctx, scope)
		if err != nil || again == token {
			t.Fatal("replayed worker token")
		}
	}
	store.revision.ACL = -1
	if token, err := issuer.IssueLifecycle(ctx, scope); token != "" || err == nil {
		t.Fatal("issued despite audit failure")
	}
	store.revision.ACL = 1
	for _, op := range []string{"getSettings", "retrieveEvidence", domain.ListRemoteSpaces, domain.FreezeWorkspace} {
		scope.Operation = op
		if token, err := issuer.IssueLifecycle(ctx, scope); err == nil || token != "" {
			t.Fatal("issued for wrong resource", op)
		}
	}
}
