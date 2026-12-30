package connection

import provider "github.com/langgenius/dify/go-api/internal/provider/domain"

// Check is the time-stamped, non-secret outcome returned by the plugin daemon.
type Check struct {
	provider.CredentialCheck
	At int64 `json:"checked_at"`
}

type CheckView struct {
	ID    string `json:"connection_id"`
	Check Check  `json:"check"`
	State string `json:"credential_status"`
}

// Only share the evidence of a refresh. Waiters load credentials from the
// tenant vault after revalidating the resulting revision and client.
type RefreshResult struct {
	View     CheckView `json:"view"`
	Revision int32     `json:"revision"`
	Client   ClientRef `json:"client"`
}

type RefreshOperation func(ensureOwned func() error) (RefreshResult, error)

type PreflightStatus struct {
	Node     string  `json:"node_id"`
	Provider string  `json:"-"`
	ID       *string `json:"connection_id"`
	State    *string `json:"status"`
	Check    *Check  `json:"check"`
}
type Preflight struct {
	Workflow    string            `json:"-"`
	Revision    string            `json:"connection_revision"`
	Connections []PreflightStatus `json:"connections"`
	Ready       bool              `json:"ready"`
}
