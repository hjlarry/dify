// Package control describes Dify's management of the KnowledgeFS control plane.
package control

import "errors"

type Counts struct {
	Total        int64            `json:"total"`
	States       map[string]int64 `json:"by_state"`
	Irreversible int64            `json:"irreversible_deletions"`
}

type Registration struct {
	Tenant, Owner, Key, Space string
	Revision                  int64
}

var ErrRegistration = errors.New("KnowledgeFS registration conflicts with an existing local identity")
var ErrRepair = errors.New("KnowledgeFS repair rejected by version, state, deletion or remote identity constraints")

type InventoryEntry struct {
	Tenant, Control, ProvisioningKey string
	Registered, Sampled              bool
}

type Orphans struct {
	Repaired []string `json:"repaired_control_space_ids"`
	Remote   []string `json:"remote_orphan_space_ids"`
	Missing  []string `json:"local_missing_remote_ids"`
	Cleanup  []string `json:"cleanup_control_space_ids"`
}
