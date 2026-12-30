package domain

import identity "github.com/langgenius/dify/go-api/internal/identity/domain"

type InactiveDataset struct{ Tenant, ID string }

type InactivityNotice struct {
	Email, Language string
	Logs            []string
	Documents       []identity.DisabledDocuments
}
