package domain

type InitialSource struct {
	Tenant, Control, Account, Command string
	Receipt, SpaceState, Workflow     string
	Attempt                           int
	Payload                           Object
}

type InitialOutcome string

const (
	SourcePending  InitialOutcome = "queued"
	SourceFailed   InitialOutcome = "failed"
	SourceImported InitialOutcome = "completed"
)
