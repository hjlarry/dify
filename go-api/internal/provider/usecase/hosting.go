package usecase

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type Offer struct {
	Credentials domain.Credentials `json:"-"`
	Unit        string
	Models      map[string][]string
}
type Hosting struct {
	Catalog map[string][]string
	Offers  map[domain.ID]Offer
	Prices  map[string]int64
}

// Bind at most one workspace credit pool. Legacy paid/trial rows do not
// authorize a hosted key. Only third-party free grants are backed by SQL.
func (s *Service) bindHosting(ctx context.Context, w *Workspace, target domain.Target) error {
	legacy := w.Config.System
	w.Config.System = map[domain.ID][]domain.Quota{}
	if !s.Auth.Config.BillingEnabled || len(s.Hosting.Offers) == 0 {
		return nil
	}
	// A user-supplied key does not spend hosted credits or require a
	// billing lookup. Also avoid resolving any unrelated provider.
	if target.Model != "" && w.Config.Preferred[target.Provider] != "system" {
		if _, ok := w.Config.Runtime(target); ok {
			return nil
		}
	}
	w.prices = s.Hosting.Prices
	var balance *commercial.Balance
	var balanceUnavailable bool
	tenant, bucket := w.Scope.Tenant, ""
	for _, p := range w.Providers {
		if target.Model != "" && p.ID != target.Provider {
			continue
		}
		offer, ok := s.Hosting.Offers[p.ID]
		if !ok || p.Source != "marketplace" {
			continue
		}
		if bucket == "" {
			if s.Auth.SaaS == nil {
				return commercial.ErrInvalidQuota
			}
			ent, err := s.Auth.SaaS.Subscription(ctx, tenant, true)
			if errors.Is(err, commercial.ErrBillingUnavailable) {
				// Without a known plan, none of the hosted buckets qualify.
				return nil
			}
			if err != nil {
				return err
			}
			if ent.Plan != "sandbox" && ent.Plan != "professional" && ent.Plan != "team" {
				return commercial.ErrInvalidQuota
			}
			bucket = ent.CreditBucket()
		}
		allowed, offered := offer.Models[bucket]
		if offer.Unit != "tokens" && (!offered || balanceUnavailable) {
			continue
		}
		manifest, err := s.Daemon.Manifest(ctx, tenant, p.Identifier)
		if err != nil {
			return err
		}
		if manifest["verified"] != true {
			continue
		}
		if offer.Unit == "tokens" {
			for _, row := range legacy[p.ID] {
				if row.Name == "free" && row.Valid && row.Limit != nil && row.Used != nil && row.CredentialID != "" {
					row.Unit = "tokens"
					w.Config.System[p.ID] = []domain.Quota{row}
					break
				}
			}
			continue
		}
		if balance == nil {
			b, err := s.Auth.SaaS.Balance(ctx, tenant, bucket)
			if errors.Is(err, commercial.ErrBillingUnavailable) {
				// Keep workspace credentials and independent free grants available.
				balanceUnavailable = true
				continue
			}
			if err != nil {
				return err
			}
			if b.Quota < -1 || b.Usage < 0 {
				return commercial.ErrInvalidQuota
			}
			balance = &b
		}
		q := domain.Quota{Binding: domain.Binding{Valid: balance.Remaining() != 0}, Name: bucket, Unit: offer.Unit, Models: allowed, Limit: &balance.Quota, Used: &balance.Usage, Hosted: offer.Credentials}
		w.Config.System[p.ID] = []domain.Quota{q}
	}
	return nil
}

type selection struct {
	credential domain.Credential
	modelKey   bool
	plain      domain.Credentials
	cost       *domain.Cost
}

func (w Workspace) hosted(id domain.ID) (domain.Quota, bool) {
	list := w.Config.System[id]
	if len(list) == 0 {
		return domain.Quota{}, false
	}
	return list[0], true
}

func (w Workspace) pick(t domain.Target) (selection, error) {
	if !w.Config.IsEnabled(t) {
		return selection{}, domain.ErrCredentials
	}
	q, hosted := w.hosted(t.Provider)
	if !hosted || w.Config.Preferred[t.Provider] != "system" {
		if key, ok := w.Config.Active(t); ok {
			return selection{credential: key, modelKey: true}, nil
		}
		if key, ok := w.Config.Runtime(t); ok {
			return selection{credential: key}, nil
		}
		for _, key := range []domain.Target{t, {Provider: t.Provider}} {
			if b := w.Config.Custom[key]; b.Valid && b.CredentialID != "" {
				return selection{}, domain.ErrCredentials
			}
		}
	}
	if !hosted || q.Limit == nil || q.Used == nil {
		return selection{}, domain.ErrCredentials
	}
	if len(q.Models) > 0 && !slices.Contains(q.Models, t.Model) {
		return selection{}, domain.ErrCredentials
	}
	p, err := w.Provider(t)
	if err != nil {
		return selection{}, err
	}
	if !slices.ContainsFunc(p.Models(), func(m domain.Object) bool {
		return m["model"] == t.Model && m["model_type"] == t.Type && m["deprecated"] != true
	}) {
		return selection{}, domain.ErrMissing
	}
	if q.Name == "free" {
		if t.Type != "llm" {
			return selection{}, commercial.ErrInvalidQuota
		}
		if *q.Limit >= 0 && *q.Used >= *q.Limit {
			return selection{}, commercial.ErrQuotaExceeded
		}
		credential, ok := w.Config.Credential(domain.Target{Provider: t.Provider}, q.CredentialID)
		if !ok || credential.Encrypted == "" {
			return selection{}, domain.ErrCredentials
		}
		chosen := selection{credential: credential}
		if *q.Limit != -1 {
			chosen.cost = &domain.Cost{Bucket: "free", ProviderRow: q.ID}
		}
		return chosen, nil
	}
	price := int64(1)
	if n, ok := w.prices[t.Model]; ok && q.Unit == "credits" {
		price = n
	}
	if price < 0 || len(q.Hosted) == 0 {
		return selection{}, commercial.ErrInvalidQuota
	}
	chosen := selection{plain: maps.Clone(q.Hosted)}
	if q.Unit == "times" {
		chosen.plain["base_model_name"] = t.Model
	}
	if *q.Limit != -1 && price != 0 {
		if *q.Limit-*q.Used < price {
			return selection{}, commercial.ErrQuotaExceeded
		}
		chosen.cost = &domain.Cost{Bucket: q.Name, Amount: price}
	}
	return chosen, nil
}

func restricted(q domain.Quota) []Object {
	items := make([]Object, 0, len(q.Models))
	for _, model := range q.Models {
		item := Object{"model": model, "model_type": "llm", "base_model_name": nil}
		if q.Unit == "times" {
			item["base_model_name"] = model
			if strings.HasPrefix(model, "text-embedding-") {
				item["model_type"] = "text-embedding"
			}
		}
		items = append(items, item)
	}
	return items
}

func (s *Service) TrialModels(ctx context.Context, tenant string) ([]string, error) {
	bucket := ""
	if s.Auth.Config.Edition == "CLOUD" {
		info, err := s.Auth.SaaS.Subscription(ctx, tenant, true)
		if errors.Is(err, commercial.ErrBillingUnavailable) {
			return []string{}, nil
		}
		if err != nil {
			return nil, err
		}
		bucket = info.CreditBucket()
	}
	return s.Hosting.Catalog[bucket], nil
}
