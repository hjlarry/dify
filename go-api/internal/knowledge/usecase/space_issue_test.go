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
