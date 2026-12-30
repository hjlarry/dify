package commercial

import (
	"context"
	"errors"
)

// RetentionBilling never substitutes a default plan when eligibility is
// unknown. A subscription name alone cannot authorize deleting data.
type RetentionBilling interface {
	CleanupExemptions(ctx context.Context) ([]string, error)
	SandboxExpirations(ctx context.Context, tenants []string) (map[string]int64, error)
}

var errNoRetentionBilling = errors.New("Cloud retention billing unavailable")

func (CommunityPorts) CleanupExemptions(context.Context) ([]string, error) {
	return nil, errNoRetentionBilling
}
func (CommunityPorts) SandboxExpirations(context.Context, []string) (map[string]int64, error) {
	return nil, errNoRetentionBilling
}
