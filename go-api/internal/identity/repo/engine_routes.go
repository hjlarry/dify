package repo

import (
	"context"
	"crypto/sha256"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type cachedOwner struct {
	tenant string
	until  time.Time
}

func (s *EngineStore) RouteTenant(ctx context.Context, who domain.EngineIdentity) (string, error) {
	q := sqlc.New(s.db)
	switch who.Kind {
	case domain.EngineAccount:
		// The same cookie survives a workspace switch on either runtime.
		return q.EngineAccountTenant(ctx, who.Key)
	case domain.EngineKnowledge, domain.EngineForm:
		return lookupOwner(ctx, q, who)
	}
	// Only cache ownership of stable public routes. Never cache credentials,
	// permissions or failures, and never write usage from this lookup.
	digest := sha256.Sum256([]byte(string(rune(who.Kind)) + who.Key + "\x00" + who.AppID))
	if v, ok := s.owners.Get(digest); ok {
		owner := v.(cachedOwner)
		if time.Now().Before(owner.until) {
			return owner.tenant, nil
		}
	}
	tenant, err := lookupOwner(ctx, q, who)
	if err == nil && tenant != "" {
		s.owners.Add(digest, cachedOwner{tenant: tenant, until: time.Now().Add(30 * time.Second)})
	}
	return tenant, err
}

func lookupOwner(ctx context.Context, q *sqlc.Queries, who domain.EngineIdentity) (string, error) {
	switch who.Kind {
	case domain.EngineService:
		sub, err := resolve(ctx, q, domain.ServiceKey{Token: who.Key, AppID: who.AppID}, false)
		return sub.TenantID, err
	case domain.EngineDataset:
		if strings.HasPrefix(who.Key, "sk-") {
			grant, err := q.GetResourceKey(ctx, who.Key)
			return grant.TenantID, err
		}
		key, err := q.ProductToken(ctx, who.Key)
		return key.Tenant, err
	case domain.EngineSite:
		site, err := q.WebPublication(ctx, sqlc.WebPublicationParams{Code: who.Key, App: who.AppID})
		return site.Tenant, err
	case domain.EngineForm:
		form, err := q.FindRuntimeRecipient(ctx, who.Key)
		return form.Tenant, err
	case domain.EngineMCP:
		app, err := q.ResolveMCPCode(ctx, who.Key)
		return app.Tenant, err
	case domain.EngineKnowledge:
		digest := domain.OAuthDigest(who.Key)
		b, err := q.FindOAuthBearer(ctx, &digest)
		if err != nil {
			return "", err
		}
		if b.Expired || b.AccountStatus != "active" || (b.Resource != domain.KnowledgeResource && b.Resource != domain.OriginalKnowledgeResource) {
			return "", domain.ErrBearerInvalid
		}
		return b.Tenant, nil
	case domain.EngineWebhook:
		return q.EngineWebhookTenant(ctx, who.Key)
	case domain.EnginePlugin:
		tenants, err := q.EngineTriggerTenants(ctx, who.Key)
		if err != nil {
			return "", err
		}
		if len(tenants) == 1 {
			return tenants[0], nil
		}
	}
	return "", domain.ErrNoWorkspace
}
