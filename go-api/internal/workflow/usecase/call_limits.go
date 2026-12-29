package usecase

import (
	"context"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

type CallLimits struct {
	Primary               int
	Plans                 map[string]int
	Timeout, Lease, Retry time.Duration
}

func DefaultCallLimits() CallLimits {
	return CallLimits{Primary: 4, Plans: map[string]int{"sandbox": 2, "professional": 4, "team": 8}, Timeout: 15 * time.Minute, Lease: 2 * time.Minute, Retry: 5 * time.Second}
}

// Resolve subscription data before claiming a workspace lock. Missing
// billing data can only select the smallest configured Cloud allowance.
func (l CallLimits) Slots(ctx context.Context, tenant string, cloud bool, saas commercial.SaaSPort) int {
	if !cloud {
		return l.Primary
	}
	floor := 0
	for _, n := range l.Plans {
		if n > 0 && (floor == 0 || n < floor) {
			floor = n
		}
	}
	if floor == 0 {
		return 1
	}
	if saas != nil {
		if plans, err := saas.Plans(ctx, []string{tenant}); err == nil && plans[tenant] != "" {
			if n := l.Plans[plans[tenant]]; n > 0 {
				return n
			}
		}
	}
	return floor
}
