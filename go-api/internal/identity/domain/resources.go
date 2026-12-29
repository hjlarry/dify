package domain

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

var ErrTokenOwner = Reject(403, "forbidden", "Only workspace owners may manage resource access tokens.")
var ErrTokenMissing = Reject(404, "not_found", "Resource access token not found.")

type Resource struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}
type TokenChange struct {
	Name      string     `json:"name"`
	Resources []Resource `json:"resources"`
}

// Normalize sorts resource locks in the same order as 1.21.1. Identical
// bindings are idempotent, and retained relations keep their original ID.
func (change *TokenChange) Normalize() error {
	change.Name = strings.TrimSpace(change.Name)
	if change.Name == "" {
		return Reject(400, "bad_request", "Name is required.")
	}
	if utf8.RuneCountInString(change.Name) > 255 || strings.ContainsRune(change.Name, 0) {
		return Reject(400, "bad_request", "Invalid name.")
	}
	if len(change.Resources) == 0 {
		return Reject(400, "bad_request", "At least one resource is required.")
	}
	for n, v := range change.Resources {
		id, err := uuid.Parse(v.ID)
		if err != nil || v.Type != "app" && v.Type != "knowledge" {
			return Reject(400, "bad_request", "Invalid resource.")
		}
		change.Resources[n].ID = id.String()
	}
	slices.SortFunc(change.Resources, func(a, b Resource) int {
		if a.Type == b.Type {
			return cmp.Compare(a.ID, b.ID)
		}
		return cmp.Compare(a.Type, b.Type)
	})
	change.Resources = slices.Compact(change.Resources)
	return nil
}

type TokenRow struct {
	TokenID      string  `json:"token_id"`
	RelationID   string  `json:"relation_id"`
	Name         string  `json:"name"`
	TrackID      string  `json:"track_id"`
	Token        *string `json:"token"`
	Masked       string  `json:"masked_token"`
	ResourceType string  `json:"resource_type"`
	ResourceID   string  `json:"resource_id"`
	ResourceName string  `json:"resource_name"`
	CreatedAt    int64   `json:"created_at"`
	LastUsedAt   *int64  `json:"last_used_at"`
}

type TokenStore interface {
	TokenPage(ctx context.Context, s ConsoleSubject, keyword string, page, limit int) ([]TokenRow, int64, error)
	SaveToken(ctx context.Context, s ConsoleSubject, id string, change TokenChange) ([]TokenRow, error)
	RevokeToken(ctx context.Context, s ConsoleSubject, id, relation string) error
}

// Visibility is the list-level decision shared by Console browsing and
// personal token selection. Legacy per-dataset permissions still apply.
type Visibility struct {
	All, IncludeOwn bool
	IDs             []string
}
