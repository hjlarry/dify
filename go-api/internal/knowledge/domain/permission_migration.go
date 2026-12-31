package domain

// LegacyDatasetAccess captures the effective partial grants in the dataset's workspace.
type LegacyDatasetAccess struct {
	Tenant, Dataset, Actor, Permission string
	Accounts                           []string
}
