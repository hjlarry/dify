package control

import "github.com/google/uuid"

type BackfillReport struct {
	Tenant      string `json:"tenant_id"`
	Registered  int    `json:"control_spaces_registered"`
	Granted     int    `json:"permissions_granted"`
	Quarantined int    `json:"quarantined"`
	Issues      int    `json:"open_issues"`
	Phase       string `json:"phase"`
	Applied     bool   `json:"applied"`
}

type Issue struct {
	Key, Kind, Resource, ID string
	Details                 Record
}

type Quarantine struct {
	Kind, ID, Reason, Disposition string
	Details                       Record
}

func (s LegacySpace) VisibilityMode() string {
	switch s.Visibility {
	case "all_members":
		return "all_team_members"
	case "partial_members":
		return "partial_members"
	default:
		return "only_me"
	}
}

func (s LegacySpace) Operation(tenant string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify-kfs-cutover-backfill:"+tenant+":"+s.ID)).String()
}

func (s LegacySpace) SpaceIssue(prefix, kind string, details Record) Issue {
	return Issue{prefix + ":" + s.ID, kind, "knowledge_space", s.ID, details}
}

func optionalID(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func (s LegacySpace) Evidence() ([]Issue, []Quarantine) {
	var issues []Issue
	var quarantine []Quarantine
	for _, p := range s.Permissions {
		if p.Account != "" {
			continue
		}
		key := s.ID + ":" + p.Subject
		issues = append(issues, Issue{"subject:" + key, "unresolved_subject", "subject", p.Subject, Record{"knowledge_space_id": s.ID}})
		quarantine = append(quarantine, Quarantine{"subject", key, "UNRESOLVED_SUBJECT", "isolate", Record{"role": p.Role}})
	}
	if s.External == nil || s.Visibility == "unknown" {
		issues = append(issues, s.SpaceIssue("unknown-access", "unknown_external_access", Record{"effective_external_access": false, "effective_visibility": s.VisibilityMode()}))
	}
	for _, k := range s.Keys {
		quarantine = append(quarantine, Quarantine{"legacy_api_key", k.ID, "ROTATION_REQUIRED", "rotate_credential", Record{"knowledge_space_id": s.ID, "prefix": k.Prefix, "last4": k.Last4}})
	}
	for _, t := range s.Tasks {
		quarantine = append(quarantine, Quarantine{"task", t.ID, "LEGACY_TASK_CLASSIFICATION", t.Disposition(), Record{"knowledge_space_id": s.ID, "state": t.State, "subject_id": optionalID(t.Subject), "account_id": optionalID(t.Account), "expires_at": t.Expires}})
	}
	for _, orphan := range s.Orphans {
		quarantine = append(quarantine, Quarantine{"orphan_resource", orphan, "ORPHAN_RESOURCE", "pending", Record{"knowledge_space_id": s.ID}})
	}
	if s.Owner == "" {
		issues = append(issues, s.SpaceIssue("owner", "unresolved_subject", Record{"subject_id": s.Subject}))
		quarantine = append(quarantine, Quarantine{"control_space", s.ID, "UNRESOLVED_OWNER", "pending", Record{"subject_id": s.Subject}})
	}
	return issues, quarantine
}

func (r *BackfillReport) CountQuarantine(items []Quarantine) {
	for _, q := range items {
		if q.Disposition != "migratable" {
			r.Quarantined++
		}
	}
}

// The release projects candidate grants in dry-run, including explicit
// owner permissions. Applied counts are newly inserted rows only.
func (in WorkspaceInventoryInput) ProjectBackfill() BackfillReport {
	r := BackfillReport{Tenant: in.Tenant, Phase: "inventory"}
	for _, space := range in.Spaces {
		issues, qs := space.Evidence()
		r.Issues += len(issues)
		r.CountQuarantine(qs)
		if space.Owner != "" {
			r.Registered++
			r.Granted++
		}
		for _, p := range space.Permissions {
			if p.Account != "" {
				r.Granted++
			}
		}
	}
	return r
}
