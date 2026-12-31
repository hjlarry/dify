package archive

import (
	"github.com/google/uuid"
	"slices"
	"strings"
)

// A zero year or month broadens the manifest listing. Always scope
// by either known tenants or hexadecimal prefixes, never a mix.
type Backfill struct {
	Tenants, Prefixes  []string
	Year, Month, Limit int
	Dry                bool
}

func (f Backfill) Valid() bool {
	if f.Year < 0 || f.Year > 9999 || f.Month < 0 || f.Month > 12 || f.Month != 0 && f.Year == 0 || f.Limit < 0 || len(f.Tenants) > 0 && len(f.Prefixes) > 0 {
		return false
	}
	for _, tenant := range f.Tenants {
		id, err := uuid.Parse(tenant)
		if err != nil || id.String() != tenant {
			return false
		}
	}
	for _, p := range f.Prefixes {
		if len(p) != 1 || !strings.Contains("0123456789abcdef", p) {
			return false
		}
	}
	return true
}

func (f Backfill) Includes(m WorkspaceMonth) bool {
	return m.Valid() && m.Tenant != "" && (len(f.Tenants) == 0 || slices.Contains(f.Tenants, m.Tenant)) &&
		(len(f.Prefixes) == 0 || slices.Contains(f.Prefixes, m.Tenant[:1])) &&
		(f.Year == 0 || f.Year == m.Year) && (f.Month == 0 || f.Month == m.Month)
}
