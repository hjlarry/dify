package domain

import identity "github.com/langgenius/dify/go-api/internal/identity/domain"

var ErrUpgradeMissing = identity.Reject(404, "not_found", "Upgrade job was not found")

// Only these fields are visible on the Console. Snapshots and dispatch
// metadata can contain private permissions or source configuration.
type UpgradeJob struct {
	ID                 string  `json:"id"`
	Dataset            string  `json:"old_dataset_id"`
	Control            *string `json:"new_control_space_id"`
	Status             string  `json:"status"`
	Stage              string  `json:"stage"`
	SnapshotAt         string  `json:"snapshot_at"`
	TotalDocuments     int32   `json:"total_documents"`
	CompletedDocuments int32   `json:"completed_documents"`
	TotalSources       int32   `json:"total_sources"`
	CompletedSources   int32   `json:"completed_sources"`
	LastErrorCode      *string `json:"last_error_code"`
	LastErrorMessage   *string `json:"last_error_message"`
	CompletedAt        *string `json:"completed_at"`
}

type UpgradeDiscovery struct {
	Job        *UpgradeJob `json:"job"`
	CanUpgrade bool        `json:"can_upgrade"`
	CanRetry   bool        `json:"can_retry"`
	Reason     *string     `json:"block_reason"`
}

func DiscoverUpgrade(job *UpgradeJob, enabled bool, provider string) UpgradeDiscovery {
	result := UpgradeDiscovery{Job: job}
	reason := ""
	switch {
	case !enabled:
		reason = "feature_disabled"
	case provider == "external":
		reason = "unsupported_dataset_provider"
	case job != nil && (job.Status == "queued" || job.Status == "running"):
		reason = "upgrade_in_progress"
	case job != nil && job.Status == "failed":
		reason = "retry_required"
		result.CanUpgrade, result.CanRetry = true, true
	default:
		result.CanUpgrade = true
	}
	if reason != "" {
		result.Reason = &reason
	}
	return result
}

type UpgradeModel struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

func (c UpgradeModel) Present() bool { return c.Provider != "" && c.Model != "" }

type UpgradePreferences struct {
	Latest           *UpgradeJob
	Provider         string
	Legacy, Defaults map[string]UpgradeModel
}

type UpgradeSuggestion struct {
	Value     *UpgradeModel `json:"value"`
	Source    *string       `json:"source"`
	Available bool          `json:"available"`
	Reason    *string       `json:"unavailable_reason"`
}

type UpgradePreparation struct {
	UpgradeDiscovery
	Models map[string]UpgradeSuggestion `json:"models"`
}
