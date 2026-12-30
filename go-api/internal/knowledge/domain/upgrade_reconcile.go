package domain

type UpgradeReconciliation struct {
	Job, Receipt, Tenant, Owner, Control string
	Config                               Object
	Documents                            []UpgradeTarget
}

// Enabled is captured from the old document. Applied means the availability
// checkpoint has committed and a metadata retry must respect later edits.
type UpgradeTarget struct {
	ID, Asset, Logical, Source, ProviderItem string
	Metadata                                 Object
	Enabled, Applied                         bool
}

type UpgradeProgress struct {
	Item, Logical       string
	Available, Finished bool
	Failure             string
}
