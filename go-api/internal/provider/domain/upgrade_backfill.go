package domain

import "slices"

// The original workspace policy was marked tool by the schema migration.
// The oldest surviving policy is the fallback when there is no tool row.
type UpgradePolicy struct {
	Category string
	UpgradeSettings
}

type UpgradePolicies []UpgradePolicy

func (rows UpgradePolicies) source() UpgradeSettings {
	for _, p := range rows {
		if p.Category == "tool" {
			return p.UpgradeSettings
		}
	}
	if len(rows) > 0 {
		return rows[0].UpgradeSettings
	}
	return UpgradeSettings{}
}

func (rows UpgradePolicies) NeedsCatalog() bool {
	src := rows.source()
	return len(src.Exclude)+len(src.Include) > 0
}

// Backfill returns only changed categories. Keep the source slices immutable
// while splitting both lists so order and repeated IDs survive filtering.
func (rows UpgradePolicies) Backfill(tenant string, installed map[string]string) (changes UpgradePolicies, created int) {
	if len(rows) == 0 {
		return nil, 0
	}
	current := map[string]UpgradeSettings{}
	for _, p := range rows {
		current[p.Category] = p.UpgradeSettings
	}
	src := rows.source()
	split := rows.NeedsCatalog()
	defaults := src.Setting == "fix_only" && src.Time == 0 && src.Mode == "exclude" && !split
	filter := func(ids []string, category string) []string {
		out := []string{}
		for _, id := range ids {
			if installed[id] == category {
				out = append(out, id)
			}
		}
		return out
	}
	for _, category := range PluginCategories() {
		old, exists := current[category]
		u := old
		if !exists {
			u = src
			created++
		}
		if defaults {
			u.Setting = "fix_only"
			if category == "model" {
				u.Setting = "latest"
			}
			u.Time = DefaultUpgradeTime(tenant)
		}
		if split {
			u.Exclude = filter(src.Exclude, category)
			u.Include = filter(src.Include, category)
		}
		if !exists || u.Setting != old.Setting || u.Time != old.Time || !slices.Equal(u.Include, old.Include) || !slices.Equal(u.Exclude, old.Exclude) {
			changes = append(changes, UpgradePolicy{Category: category, UpgradeSettings: u})
		}
	}
	return changes, created
}

func (rows UpgradePolicies) UnknownPlugins(installed map[string]string) []string {
	u := rows.source()
	var missing []string
	for _, ids := range [][]string{u.Exclude, u.Include} {
		for _, id := range ids {
			if installed[id] == "" && !slices.Contains(missing, id) {
				missing = append(missing, id)
			}
		}
	}
	return missing
}
