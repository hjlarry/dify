package domain

import (
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"time"
)

var (
	ErrStageMissing  = identity.Reject(404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
	ErrStageConflict = identity.Reject(409, "conflict", "A conflict happened while processing the request. The resource might have been modified while the request was being processed.")
	ErrStageInvalid  = identity.Reject(422, "unprocessable_entity", "The request was well-formed but was unable to be followed due to semantic errors.")
)

type StageKey struct{ Tenant, Account, ID string }

type StagedUpload struct {
	StageKey
	FileID, Key, Name, Media, Checksum           string
	Size, Version                                int64
	Expires                                      time.Time
	Status, Control, Remote, Session, Asset, Job string
}

type StageRelease struct{ ID, Key string }

// NextClaim runs while holding the upload row lock. Prepared uploads belong
// to the remote session even after expiration. Only the sweeper may expire
// unprepared, inactive rows so their bytes are durably marked for removal.
func (u StagedUpload) NextClaim(control string, expired bool) (string, error) {
	switch u.Status {
	case "claimed":
		if u.Control != control || u.Asset == "" || u.Job == "" {
			return "", ErrStageConflict
		}
		return u.Status, nil
	case "aborted", "expired":
		return "", ErrStageMissing
	case "claiming", "failed", "uploaded":
	default:
		return "", ErrStageConflict
	}
	if expired {
		if u.Status != "claiming" && u.Session == "" {
			return "", ErrStageMissing
		}
		return "expired", ErrStageMissing
	}
	if u.Control != "" && u.Control != control {
		return "", ErrStageConflict
	}
	return "claiming", nil
}

func (u StagedUpload) CanAbort() (bool, error) {
	switch u.Status {
	case "aborted", "expired":
		return false, nil
	case "uploaded", "failed":
		if u.Session == "" {
			return true, nil
		}
	}
	return false, ErrStageConflict
}
