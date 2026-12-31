package control

import (
	"errors"
	"math"
)

type LegacyDependencyInput struct {
	Key        string  `json:"dependency_key"`
	Kind       string  `json:"kind"`
	Table      string  `json:"table_name"`
	Column     string  `json:"column_name"`
	Constraint *string `json:"constraint_name"`
	Active     int64   `json:"active_rows"`
	Migrated   int64   `json:"migrated_rows"`
}

type Dashboard struct {
	Tenant       string                  `json:"tenant_id"`
	Ready        bool                    `json:"ready"`
	Snapshots    int                     `json:"permission_snapshot_dependencies"`
	Keys         int                     `json:"foreign_key_dependencies"`
	Active       int64                   `json:"active_rows"`
	Dependencies []LegacyDependencyInput `json:"dependencies"`
	Applied      bool                    `json:"applied"`
}

func DependencyDashboard(tenant string, items []LegacyDependencyInput, apply bool) (Dashboard, error) {
	r := Dashboard{Tenant: tenant, Dependencies: items, Applied: apply}
	if items == nil {
		r.Dependencies = []LegacyDependencyInput{}
	}
	for _, item := range items {
		if item.Active > math.MaxInt64-r.Active {
			return Dashboard{}, errors.New("dependency count exceeds supported range")
		}
		r.Active += item.Active
		if item.Kind == "permission_snapshot" {
			r.Snapshots++
		} else {
			r.Keys++
		}
	}
	r.Ready = r.Active == 0
	return r, nil
}

func (d LegacyDependencyInput) Issue() Issue {
	kind := "legacy_foreign_key_dependency"
	if d.Kind == "permission_snapshot" {
		kind = "legacy_snapshot_dependency"
	}
	return Issue{Key: "legacy:" + d.Key, Kind: kind, Resource: "legacy_dependency", ID: d.Key,
		Details: d}
}
