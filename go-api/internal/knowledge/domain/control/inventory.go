package control

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type Watermark struct {
	Membership int64 `json:"membership_epoch"`
	SpaceACL   int64 `json:"space_acl_epoch"`
	External   int64 `json:"external_access_epoch"`
	Policy     int64 `json:"content_policy_revision"`
}

type WorkspaceInventoryInput struct {
	Tenant string        `json:"tenant_id"`
	Source Watermark     `json:"source_revision_watermark"`
	Tasks  int64         `json:"task_watermark"`
	Spaces []LegacySpace `json:"spaces"`
}

type LegacySpace struct {
	ID          string             `json:"knowledge_space_id"`
	Revision    int64              `json:"knowledge_space_revision"`
	Key         string             `json:"provisioning_key"`
	Subject     string             `json:"owner_subject_id"`
	Owner       string             `json:"owner_account_id"`
	Visibility  string             `json:"visibility"`
	External    *bool              `json:"external_access_enabled"`
	Permissions []LegacyPermission `json:"permissions"`
	Keys        []LegacyKey        `json:"legacy_api_keys"`
	Tasks       []LegacyTask       `json:"tasks"`
	Orphans     []string           `json:"orphan_resource_ids"`
}

type LegacyPermission struct {
	Subject string `json:"subject_id"`
	Account string `json:"account_id"`
	Role    string `json:"role"`
}
type LegacyKey struct {
	ID     string `json:"key_id"`
	Prefix string `json:"prefix"`
	Last4  string `json:"last4"`
}
type LegacyTask struct {
	ID      string        `json:"task_id"`
	Subject string        `json:"subject_id"`
	Account string        `json:"account_id"`
	State   string        `json:"state"`
	Expires *LegacyExpiry `json:"expires_at"`
}

func (t LegacyTask) Disposition() string {
	switch {
	case t.Subject == "" || strings.HasPrefix(t.Subject, "dify-workspace:") || t.Account == "":
		return "isolate"
	case t.State == "running" || t.State == "paused":
		return "wait_for_completion"
	case t.State == "queued":
		return "migratable"
	default:
		return "cancel"
	}
}

func (in WorkspaceInventoryInput) validate() error {
	ids, keys := map[string]bool{}, map[string]bool{}
	for _, space := range in.Spaces {
		if ids[space.ID] || keys[space.Key] {
			return errors.New("duplicate KnowledgeFS space or provisioning key")
		}
		ids[space.ID], keys[space.Key] = true, true
		resolved := map[string]bool{}
		for _, p := range space.Permissions {
			if p.Account == "" {
				continue
			}
			if resolved[p.Account] || p.Account == space.Owner && p.Role != "owner" {
				return errors.New("conflicting resolved permission or owner role")
			}
			resolved[p.Account] = true
		}
	}
	return nil
}

func (in WorkspaceInventoryInput) Report(apply, replay bool) Record {
	counts := map[string]int{}
	var permissions, unresolved, unknown, keys, orphans int
	for _, s := range in.Spaces {
		if s.Owner == "" {
			unresolved++
		}
		if s.External == nil {
			unknown++
		}
		permissions += len(s.Permissions)
		for _, p := range s.Permissions {
			if p.Account == "" {
				unresolved++
			}
		}
		for _, t := range s.Tasks {
			counts[t.Disposition()]++
		}
		keys += len(s.Keys)
		orphans += len(s.Orphans)
	}
	return Record{
		"tenant_id": in.Tenant, "spaces": len(in.Spaces), "permissions": permissions, "unresolved_subjects": unresolved,
		"unknown_external_access": unknown, "legacy_keys_requiring_rotation": keys, "tasks_by_disposition": counts,
		"orphan_resources": orphans, "applied": apply, "replayed": replay,
	}
}

type LegacyExpiry string

func (e *LegacyExpiry) UnmarshalJSON(data []byte) error {
	var raw string
	if json.Unmarshal(data, &raw) != nil {
		return errInvalidInput
	}
	layout := "2006-01-02T15:04:05"
	stamp, err := time.Parse(time.RFC3339Nano, raw)
	zone := "-07:00"
	if err != nil {
		stamp, err = time.Parse(layout, raw)
		if err != nil {
			return errInvalidInput
		}
		zone = ""
	}
	stamp = stamp.Truncate(time.Microsecond)
	if stamp.Nanosecond() != 0 {
		layout += ".000000"
	}
	*e = LegacyExpiry(stamp.Format(layout + zone))
	return nil
}

// Also validate persisted watermarks on the read path. An incomplete
// ledger must not silently lower the required authorization epochs.
func (w *Watermark) UnmarshalJSON(raw []byte) error {
	var v map[string]*int64
	if json.Unmarshal(raw, &v) != nil || len(v) != 4 {
		return errInvalidInput
	}
	for key, dest := range map[string]*int64{
		"membership_epoch": &w.Membership, "space_acl_epoch": &w.SpaceACL,
		"external_access_epoch": &w.External, "content_policy_revision": &w.Policy,
	} {
		if v[key] == nil || *v[key] < 0 {
			return errInvalidInput
		}
		*dest = *v[key]
	}
	return nil
}

type FinalDeltaInput struct {
	Tenant       string    `json:"tenant_id"`
	Version      int64     `json:"expected_cas_version"`
	Final        Watermark `json:"final_revision_watermark"`
	Applied      Watermark `json:"applied_revision_watermark"`
	FinalTasks   int64     `json:"final_task_watermark"`
	AppliedTasks int64     `json:"applied_task_watermark"`
}
