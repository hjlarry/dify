package usecase

import (
	"context"
	"errors"
	"time"
)

// Community and Enterprise use the short inactivity window too. A failed
// Cloud lookup never authorizes applying that window to a paid workspace.
func (s *Service) shortRetention(ctx context.Context, tenant string) (bool, error) {
	if s.Auth.Config.Edition != "CLOUD" {
		return true, nil
	}
	sub, err := s.Auth.SaaS.Subscription(ctx, tenant, false)
	if err != nil {
		return false, err
	}
	switch sub.Plan {
	case "sandbox":
		return true, nil
	case "professional", "team":
		return false, nil
	}
	return false, errors.New("unknown workspace subscription")
}

// 1.21.1 first disables all long-idle datasets and records the documents
// for weekly notices, then applies the separate Sandbox window without logs.
func (s *Service) CleanInactiveDatasets(ctx context.Context, all, short time.Time) error {
	var first error
	for pass, cutoff := range []time.Time{all, short} {
		after := ""
		plans := map[string]bool{}
		for {
			rows, err := s.Store.InactiveDatasets(ctx, cutoff, after)
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				break
			}
			for _, r := range rows {
				if err = ctx.Err(); err != nil {
					return err
				}
				after = r.ID
				if pass == 1 {
					ok, found := plans[r.Tenant]
					if !found {
						ok, err = s.shortRetention(ctx, r.Tenant)
						if err != nil && first == nil {
							first = err
						}
						plans[r.Tenant] = ok
					}
					if !ok {
						continue
					}
				}
				if err = s.Store.DisableInactiveDataset(ctx, r, cutoff, pass == 0); err != nil && first == nil {
					first = err
				}
			}
		}
	}
	return first
}

func (s *Service) notifyInactive(ctx context.Context, tenant string) error {
	skip, err := s.shortRetention(ctx, tenant)
	if err != nil {
		return err
	}
	n, err := s.Store.InactivityNotice(ctx, tenant)
	if err != nil || len(n.Logs) == 0 {
		return err
	}
	if !skip {
		if n.Email == "" {
			return nil
		}
		if len(n.Documents) > 0 {
			if err = s.Auth.SendDisabledDocuments(ctx, n.Email, n.Language, n.Documents); err != nil {
				return err
			}
		}
	}
	// A new disable log may have arrived during mail delivery.
	return s.Store.MarkInactiveNotices(ctx, tenant, n.Logs)
}

func (s *Service) NotifyInactiveDocuments(ctx context.Context) error {
	if s.Auth.Mail == nil {
		return nil
	}
	var first error
	after := ""
	for {
		tenants, err := s.Store.PendingInactivityNotices(ctx, after)
		if err != nil {
			return err
		}
		if len(tenants) == 0 {
			return first
		}
		for _, id := range tenants {
			if err = ctx.Err(); err != nil {
				return err
			}
			after = id
			if err = s.notifyInactive(ctx, id); err != nil && first == nil {
				first = err
			}
		}
	}
}
