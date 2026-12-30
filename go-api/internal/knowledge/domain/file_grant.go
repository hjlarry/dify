package domain

import (
	"crypto/sha256"
	"encoding/base64"
	"slices"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

const MaxGrantFiles = 100

var (
	ErrInvalidGrant = identity.Reject(401, "grant_invalid", "The file grant is missing, malformed, or expired.")
	ErrGrantScope   = identity.Reject(403, "grant_scope_denied", "The file grant does not carry the required scope.")
	ErrGrantFile    = identity.Reject(404, "file_not_found", "File not found.")
	ErrGrantApp     = identity.Reject(404, "app_not_found", "App not found.")
	ErrGrantSubject = identity.Reject(400, "invalid_subject", "The subject is empty or contains a NUL byte.")
	ErrGrantTTL     = identity.Reject(400, "grant_ttl_too_long", "The requested file grant lifetime exceeds its allowed window.")
	ErrGrantRequest = identity.Reject(400, "invalid_request", "The file grant request is malformed.")
	ErrGrantCount   = identity.Reject(400, "invalid_request", "A file grant request may contain at most 100 references.")
	ErrRemoteUpload = identity.Reject(400, "remote_file_upload_error", "Error uploading remote file.")
	ErrFileRequest  = identity.Reject(400, "invalid_request", "The file request is malformed.")
)

type DeploymentUser struct{ Tenant, App, User string }
type GrantFileRef struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

type FileGrantRequest struct {
	Tenant, App, Subject string
	Anonymous            bool
	Scopes               []string
	TTL                  int64
	Deadline             *int64
	Files, Optional      []GrantFileRef
}

func ValidGrantScope(scope string) bool {
	return scope == "upload" || scope == "produce" || scope == "resolve"
}

// Derive the session key from the full value before truncating the human
// readable external ID to fit end_users.external_user_id.
func (r FileGrantRequest) Session() (string, string) {
	sum := sha256.Sum256([]byte(r.Subject))
	external := []rune(r.Subject)
	return base64.RawURLEncoding.EncodeToString(sum[:]), string(external[:min(255, len(external))])
}

func (r FileGrantRequest) Expiry(now int64) (int64, error) {
	if strings.TrimSpace(r.Subject) == "" || strings.ContainsRune(r.Subject, 0) {
		return 0, ErrGrantSubject
	}
	if r.TTL <= 0 || r.Scopes == nil {
		return 0, ErrGrantRequest
	}
	for _, scope := range r.Scopes {
		if !ValidGrantScope(scope) {
			return 0, ErrGrantRequest
		}
	}
	if len(r.Files)+len(r.Optional) > MaxGrantFiles {
		return 0, ErrGrantCount
	}
	if r.Deadline == nil {
		if r.TTL > 7200 {
			return 0, ErrGrantTTL
		}
		return now + r.TTL, nil
	}
	const runMax = 24 * 60 * 60
	const grace = 5 * 60
	switch {
	case !slices.Contains(r.Scopes, "produce"):
		return 0, identity.Reject(400, "invalid_request", "A run deadline requires the produce scope.")
	case *r.Deadline <= now:
		return 0, identity.Reject(400, "invalid_request", "The run deadline has expired.")
	case *r.Deadline > now+runMax:
		return 0, identity.Reject(400, "invalid_request", "The run deadline exceeds the workflow execution limit.")
	case r.TTL > runMax+grace:
		return 0, ErrGrantTTL
	}
	return min(now+r.TTL, *r.Deadline+grace), nil
}

type GrantedFile struct {
	GrantFileRef
	Name      string  `json:"name"`
	Size      int64   `json:"size"`
	Extension string  `json:"extension"`
	Media     *string `json:"mime_type"`
}
