package domain

import (
	"errors"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrLease  = errors.New("knowledge job lease lost")
	ErrImport = identity.Reject(404, "not_found", "The job does not exist.")
)

type Job struct {
	ID                                     int64
	Tenant, Dataset, Document, Kind, Lease string
	Attempt                                int
	Details                                Object
}

func (j Job) Scope() Scope { return Scope{Tenant: j.Tenant, Dataset: j.Dataset} }

type ImportIssue struct {
	Row     int    `json:"row,omitempty"`
	Message string `json:"message"`
}
type ImportReport struct {
	Success int           `json:"success_count"`
	Failed  int           `json:"failed_count"`
	Errors  []ImportIssue `json:"errors"`
}

func (r *ImportReport) Reject(line int, message string) {
	r.Failed++
	if len(r.Errors) < 100 {
		r.Errors = append(r.Errors, ImportIssue{line, message})
	} else if len(r.Errors) == 100 {
		r.Errors = append(r.Errors, ImportIssue{Message: "Showing the first 100 row errors."})
	}
}
func (r *ImportReport) Fail(reason string) {
	r.Failed += r.Success
	r.Success = 0
	r.Errors = append(r.Errors, ImportIssue{Message: reason})
}
