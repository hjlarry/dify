package domain

import (
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

type AgentPATStatus struct {
	Enabled          bool
	Health           string
	LastFour, Issuer *string
	Used             *time.Time
	Owner            bool
}

type IssueAgentPAT func(agentName string) (identity.PersonalCreation, string, error)

var ErrArchivedPAT = identity.Reject(409, "conflict", "Archived agent cannot be modified.")
