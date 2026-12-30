package usecase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// The store rechecks the binding and locks the authorization revision. The
// signed grant is returned only after the reservation and audit have committed.
type SpaceAuthority interface {
	AuditLifecycle(context.Context, domain.LifecycleScope, string, []byte) error
	IssueSpace(context.Context, domain.SpaceAccess, domain.SignSpace) (domain.SpaceGrant, error)
}

type SpaceIssuer struct {
	Gate             *SpaceGate
	Store            SpaceAuthority
	Key              *crypto.RS256Signer
	Issuer, Audience string
	TTL              int
	Preview          func(context.Context, domain.SpaceAccess, bool) (bool, error)
}

func (s SpaceIssuer) Issue(ctx context.Context, a domain.SpaceAccess) (domain.SpaceGrant, error) {
	var empty domain.SpaceGrant
	if a.RenewTrace != "" && (!a.Product || a.Channel != "interactive" || uuid.Validate(a.RenewTrace) != nil || a.Operation != "createDocument" && a.Operation != "uploadSmallFile") {
		return empty, domain.ErrSpaceDenied
	}
	policy, err := a.Policy()
	if err != nil {
		return empty, err
	}
	if s.Store == nil || s.Key == nil || s.TTL < 1 || s.TTL > 60 || strings.TrimSpace(s.Issuer) == "" || strings.TrimSpace(s.Audience) == "" {
		return empty, domain.ErrSpaceDisabled
	}
	if s.Gate != nil && s.Gate.Require(ctx, a.Tenant) != nil {
		return empty, domain.ErrSpaceDisabled
	}
	if a.Product && a.Control == "namespace:"+a.Tenant {
		trace := uuid.NewString()
		id := uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify-kfs-namespace:"+a.Tenant+":"+a.User+":"+trace))
		v, err := s.mint(a, policy, domain.SpaceRevision{Space: a.Tenant}, "dify-account:"+a.User, "dify-console", id.String(), trace)
		return v.Grant, err
	}
	if a.Channel == "interactive" && !a.Product {
		if s.Preview == nil {
			return empty, domain.ErrSpaceDenied
		}
		ok, err := s.Preview(ctx, a, policy.Query())
		if err != nil {
			return empty, domain.ErrSpaceDisabled
		}
		if !ok {
			return empty, domain.ErrSpaceDenied
		}
	}
	return s.Store.IssueSpace(ctx, a, func(v domain.SpaceRevision) (domain.SpaceIssuance, error) {
		return s.sign(a, policy, v)
	})
}

func (s SpaceIssuer) sign(a domain.SpaceAccess, p domain.SpacePolicy, v domain.SpaceRevision) (domain.SpaceIssuance, error) {
	var issue domain.SpaceIssuance
	if uuid.Validate(v.Space) != nil || min(v.Policy, v.ACL, v.Membership, v.External) < 0 {
		return issue, domain.ErrSpaceDisabled
	}
	principal, subject, azp := a.App, "dify-app:"+a.App, "dify-"+a.Channel
	if a.Channel == "interactive" {
		principal, subject, azp = a.User, "dify-account:"+a.User, "dify-console"
	} else if a.Channel == "service" {
		principal, subject, azp = a.User, "dify-dataset-api-key:"+a.User, "dify-service-api"
	}
	trace := a.RenewTrace
	if trace == "" {
		trace = uuid.NewString()
	}
	grant := uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify-kfs-capability:"+a.Tenant+":"+a.Channel+":"+principal+":"+trace)).String()
	if len(a.SummarySpaces) > 0 {
		ids := append(append([]string{}, a.Batch...), a.SummarySpaces...)
		digest := sha256.Sum256([]byte(strings.Join(ids, "\x00")))
		grant = "account:" + a.User + ":batch:" + hex.EncodeToString(digest[:12])
	}
	return s.mint(a, p, v, subject, azp, grant, trace)
}

// IssueLifecycle binds a short-lived worker grant to the durable command ID.
// There is no interactive reservation. The audit must commit before delivery.
func (s SpaceIssuer) IssueLifecycle(ctx context.Context, scope domain.LifecycleScope) (string, error) {
	action := scope.Action()
	if action == "" {
		return "", domain.ErrSpaceDenied
	}
	if s.Store == nil || s.Key == nil || s.TTL < 1 || s.TTL > 60 || strings.TrimSpace(s.Issuer) == "" || strings.TrimSpace(s.Audience) == "" {
		return "", domain.ErrSpaceDisabled
	}
	a := domain.SpaceAccess{SpacePrincipal: domain.SpacePrincipal{Caller: domain.Caller{Tenant: scope.Tenant}, Channel: "internal_worker"}, Control: scope.Control, Operation: scope.Operation}
	p := domain.SpacePolicy{Operation: scope.Operation, Action: action}
	signed, err := s.mint(a, p, domain.SpaceRevision{Space: scope.Remote}, "dify-worker:knowledge-fs-lifecycle", "dify-worker", scope.Trace, scope.Trace)
	if err != nil {
		return "", err
	}
	if err = s.Store.AuditLifecycle(ctx, scope, signed.Hash, signed.Audit); err != nil {
		return "", err
	}
	return signed.Grant.Token, nil
}

func (s SpaceIssuer) mint(a domain.SpaceAccess, p domain.SpacePolicy, v domain.SpaceRevision, subject, azp, grant, trace string) (domain.SpaceIssuance, error) {
	var issue domain.SpaceIssuance
	var random [24]byte
	if _, err := rand.Read(random[:]); err != nil {
		return issue, err
	}
	jti := base64.RawURLEncoding.EncodeToString(random[:])
	hash := sha256.Sum256([]byte(jti))
	revision := domain.Object{"membership_epoch": v.Membership, "space_acl_epoch": v.ACL, "external_access_epoch": v.External, "credential_revision": nil}
	resource := domain.Object{"type": "knowledge_space", "id": v.Space, "parent_id": nil}
	if a.Channel == "internal_worker" && v.Space == "" || p.ResourceType == "namespace" {
		resource = domain.Object{"type": "namespace", "id": a.Tenant, "parent_id": nil}
	}
	if p.Document {
		resource = domain.Object{"type": "document", "id": a.Resource, "parent_id": v.Space}
	} else if a.Product && a.Resource != "" {
		resource = domain.Object{"type": p.ResourceType, "id": a.Resource, "parent_id": v.Space}
	}
	scopes := []string{}
	if len(a.Batch) > 0 {
		if len(v.Spaces) != len(a.Batch) || v.Space != v.Spaces[0] {
			return issue, domain.ErrSpaceDenied
		}
		seen := map[string]bool{}
		for _, id := range v.Spaces {
			if uuid.Validate(id) != nil || seen[id] {
				return issue, domain.ErrSpaceDenied
			}
			seen[id] = true
		}
		scopes = v.Spaces
		resource = domain.Object{"type": "namespace", "id": a.Tenant, "parent_id": nil}
	}
	now := time.Now().UTC().Truncate(time.Second)
	expires := now.Add(time.Duration(s.TTL) * time.Second)
	claims := domain.Object{
		"iss": s.Issuer, "aud": s.Audience, "sub": subject, "actor": subject, "azp": azp, "namespace_id": a.Tenant,
		"caller_kind": a.Channel, "cap_ver": 2, "jti": jti, "iat": now.Unix(), "nbf": now.Unix(), "exp": expires.Unix(),
		"action": p.Action, "grant_id": grant, "authz_revision": revision, "content_scope_ids": scopes,
		"content_policy_revision": v.Policy, "resource": resource, "control_space_id": a.Control, "trace_id": trace,
	}
	token, err := s.Key.Sign(claims)
	if err != nil {
		return issue, err
	}
	// Dify 1.21.1 fingerprints sorted Python JSON and keeps only the JTI
	// digest, never the signed token or raw identifier, in audit storage.
	snapshot, err := json.Marshal(domain.Object{"actor": subject, "caller_kind": a.Channel, "authz": revision, "content_policy_revision": v.Policy, "content_scope_ids": scopes})
	if err != nil {
		return issue, err
	}
	fingerprint := sha256.Sum256([]byte(pyjson.Format(snapshot, true)))
	summary := domain.Object{
		"action": p.Action, "actor": subject, "authz_revision": revision, "caller_kind": a.Channel, "content_policy_revision": v.Policy,
		"content_scope_ids": scopes, "control_space_id": a.Control, "grant_id": grant, "namespace_id": a.Tenant, "operation_id": p.Operation,
		"resource_id": resource["id"], "resource_parent_id": resource["parent_id"], "resource_type": resource["type"], "subject": subject, "trace_id": trace,
	}
	reservation, err := json.Marshal(summary)
	if err != nil {
		return issue, err
	}
	delete(summary, "trace_id")
	summary["issued_at"], summary["expires_at"] = now, expires
	audit, err := json.Marshal(summary)
	if err != nil {
		return issue, err
	}
	return domain.SpaceIssuance{Grant: domain.SpaceGrant{SpaceAccess: a, Space: v.Space, Spaces: v.Spaces, Revision: v.Revision, Trace: trace, ExpiresAt: expires, Fingerprint: hex.EncodeToString(fingerprint[:]), Token: token},
		ID: grant, Subject: subject, Hash: "sha256:" + hex.EncodeToString(hash[:]), Issued: now, Expires: expires, Reservation: reservation, Audit: audit}, nil
}
