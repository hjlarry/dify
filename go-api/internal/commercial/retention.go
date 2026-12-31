package commercial

import (
	"context"
	"errors"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

// RetentionBilling never substitutes a default plan when eligibility is
// unknown. A subscription name alone cannot authorize deleting data.
type RetentionBilling interface {
	CleanupExemptions(ctx context.Context) ([]string, error)
	SandboxExpirations(ctx context.Context, tenants []string) (map[string]int64, error)
}

var errNoRetentionBilling = errtext.New("Cloud retention billing unavailable")

func (CommunityPorts) CleanupExemptions(context.Context) ([]string, error) {
	return nil, errNoRetentionBilling
}
func (CommunityPorts) SandboxExpirations(context.Context, []string) (map[string]int64, error) {
	return nil, errNoRetentionBilling
}

type HistoryKind uint8

const (
	MessageHistory HistoryKind = iota + 1
	WorkflowHistory
)

// A policy lasts one scan. Fetch exemptions once, but check current plans for
// every batch before database locks are acquired.
type HistoryPolicy struct {
	selfHosted bool
	billing    RetentionBilling
	exempt     map[string]bool
	graceDays  int
}

func NewHistoryPolicy(ctx context.Context, edition string, billing RetentionBilling, graceDays int) (HistoryPolicy, error) {
	if graceDays < 0 {
		return HistoryPolicy{}, errors.New("negative subscription grace period")
	}
	switch edition {
	case "COMMUNITY", "ENTERPRISE":
		return HistoryPolicy{selfHosted: true}, nil
	case "CLOUD":
		if billing == nil {
			return HistoryPolicy{}, errNoRetentionBilling
		}
	default:
		return HistoryPolicy{}, errNoRetentionBilling
	}
	ids, err := billing.CleanupExemptions(ctx)
	if err != nil {
		return HistoryPolicy{}, err
	}
	p := HistoryPolicy{billing: billing, exempt: make(map[string]bool, len(ids)), graceDays: graceDays}
	for _, id := range ids {
		p.exempt[id] = true
	}
	return p, nil
}

func (p HistoryPolicy) Eligible(ctx context.Context, kind HistoryKind, tenants []string, now time.Time) (map[string]bool, error) {
	if kind != MessageHistory && kind != WorkflowHistory {
		return nil, errors.New("unknown history type")
	}
	if !p.selfHosted && p.billing == nil {
		return nil, errNoRetentionBilling
	}
	result := make(map[string]bool)
	var candidates []string
	for _, id := range tenants {
		if _, seen := result[id]; seen || id == "" || p.exempt[id] {
			continue
		}
		result[id] = p.selfHosted
		if !p.selfHosted {
			candidates = append(candidates, id)
		}
	}
	if len(candidates) == 0 {
		return result, nil
	}
	plans, err := p.billing.SandboxExpirations(ctx, candidates)
	if err != nil {
		return nil, err
	}
	cutoff := now.UTC().AddDate(0, 0, -p.graceDays).Unix()
	for _, tenant := range candidates {
		expiry, ok := plans[tenant]
		if !ok || expiry <= 0 && expiry != -1 {
			continue
		}
		// In 1.21.1 messages require a strictly elapsed grace period.
		// For workflow runs the deadline itself is eligible, and zero disables grace.
		eligible := expiry == -1 || expiry < cutoff
		if kind == WorkflowHistory && (p.graceDays == 0 || expiry == cutoff) {
			eligible = true
		}
		result[tenant] = eligible
	}
	return result, nil
}
