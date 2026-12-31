package usecase

import (
	"context"
	"slices"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
)

type NamespaceLister interface {
	List(ctx context.Context, tenant, control string) ([]domain.RemoteSpace, error)
}

// Each workspace starts with the first candidate in reconciliation order.
// Use it to authorize one complete namespace traversal. The report never
// schedules repairs or deletions, even on an unambiguous match.
func SpaceOrphans(ctx context.Context, local []control.InventoryEntry, remote NamespaceLister) (control.Orphans, error) {
	out := control.Orphans{Repaired: []string{}, Remote: []string{}, Missing: []string{}, Cleanup: []string{}}
	for len(local) > 0 {
		if remote == nil {
			return control.Orphans{}, domain.ErrSpaceDisabled
		}
		first := local[0]
		all := map[string]bool{}
		count := 0
		for count < len(local) && local[count].Tenant == first.Tenant {
			all[local[count].ProvisioningKey] = true
			count++
		}
		spaces, err := remote.List(ctx, first.Tenant, first.Control)
		if err != nil {
			return control.Orphans{}, err
		}
		found := map[string]bool{}
		for _, s := range spaces {
			if !all[s.ProvisioningKey] {
				out.Remote = append(out.Remote, s.ID)
			}
			found[s.ProvisioningKey] = true
		}
		for _, r := range local[:count] {
			if r.Sampled && r.Registered && !found[r.ProvisioningKey] {
				out.Missing = append(out.Missing, r.Control)
			}
		}
		local = local[count:]
	}
	slices.Sort(out.Missing)
	slices.Sort(out.Remote)
	return out, nil
}
