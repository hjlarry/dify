package domain

// UpgradeStep is claimed by one delivery. The snapshot remains authoritative
// even if the old dataset is changed or deleted before this step runs.
type UpgradeStep struct {
	File, Staged                                                       string
	Item                                                               string
	Source                                                             Object
	Defaults                                                           map[string]UpgradeModel
	Job, Receipt, Tenant, Dataset, Owner                               string
	Stage, Control, SpaceState                                         string
	Retries                                                            int
	TotalSources, CompletedSources, TotalDocuments, CompletedDocuments int32
	Config, Profile, Permissions                                       Object
	Bindings                                                           []Object
	Tags                                                               []string
}

// UpgradeOutcome commits a new checkpoint or releases the same one to
// retry. Only safe, user-facing messages may be stored in Reason.
type UpgradeOutcome struct {
	Asset, Document, Compilation          string
	Connection, Source, Workflow, Warning string
	Next, Control                         string
	Profile                               Object
	Pending                               bool
	Failure, Reason                       string
}

func (j UpgradeStep) Finalize() UpgradeOutcome {
	if j.CompletedDocuments != j.TotalDocuments {
		return UpgradeFailure("Not all Dataset documents were handed off")
	}
	if j.CompletedSources != j.TotalSources {
		return UpgradeFailure("Not all Dataset Sources were created")
	}
	return UpgradeOutcome{Next: "completed"}
}

func UpgradeFailure(message string) UpgradeOutcome {
	return UpgradeOutcome{Failure: "KnowledgeFSUpgradeError", Reason: message}
}
