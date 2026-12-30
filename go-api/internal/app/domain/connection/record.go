package connection

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
)

var (
	ErrConflict     = errors.New("connection changed during operation")
	ErrConversation = errors.New("conversation not found")
	ErrIdentity     = errors.New("invalid connection identity")
	ErrNotFound     = errors.New("connection not found")
	ErrLogin        = errors.New("sign in to use personal connections")
)

// The retained Web passport identifies a browser guest within a single app.
// Session IDs, external IDs and membership are not proof of ownership.
type Guest struct {
	Tenant string `json:"tenant_id"`
	App    string `json:"app_id"`
	User   string `json:"end_user_id"`
}

type Query struct {
	Provider, Cursor string
	Limit            int
}

// Summary is the only connection data returned to a browser. It contains
// neither provider secrets nor a recoverable OAuth client or owner ID.
type Summary struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	Provider         string  `json:"provider"`
	Kind             string  `json:"credential_type"`
	Status           string  `json:"credential_status"`
	AccountLabel     *string `json:"account_label"`
	Expires          *int64  `json:"expires_at"`
	Created          int64   `json:"created_at"`
	Updated          int64   `json:"updated_at"`
	Active           int64   `json:"last_active_at"`
	ManualRevocation bool    `json:"manual_revocation_required_on_expiry"`
}

type Page struct {
	Data []Summary `json:"data"`
	Next *string   `json:"next_cursor"`
	More bool      `json:"has_more"`
}

type Record struct {
	Info      Summary
	Revision  int32
	Sealed    string `json:"-"`
	ClientRef `json:"-"`
}

type Guard struct {
	ID       string
	Revision int32
}

func (r Record) Guard() Guard { return Guard{ID: r.Info.ID, Revision: r.Revision} }

type Acceptance struct{ Revision, Source string }
type NewKey struct {
	Workflow, Provider, Name string
	Sealed                   string `json:"-"`
	Approval                 Acceptance
}
type Change struct {
	Name, State string
	Sealed      string `json:"-"`
	Touch       bool
	Approval    Acceptance
}

type Inactive struct {
	Guest
	ID       string
	Activity time.Time
}

type Store interface {
	InactiveGuests(ctx context.Context, before time.Time, after Inactive, batch int) ([]Inactive, error)
	ExpireGuest(ctx context.Context, candidate Inactive, before time.Time) (Record, error)
	GuestChoices(ctx context.Context, g Guest, conversation string) (Choices, error)
	GuestRecords(ctx context.Context, g Guest, ids []string) (map[string]Record, error)
	GuestApprovals(context.Context, Guest) ([]Contract, error)
	CompleteGuestPreflight(context.Context, Guest, Selection) error
	ReplaceGuestChoices(context.Context, Guest, Selection) error
	SaveGuestOAuth(context.Context, Attempt) (string, error)
	CommitGuestGrant(context.Context, Attempt, Grant, Acceptance) (Summary, error)
	RefreshGuestGrant(context.Context, Guest, Guard, RefreshOperation) (RefreshResult, error)
	CheckGuestGrant(context.Context, Guest, OAuthCheck) (Record, error)
	TakeGuestOAuth(context.Context, string) (Attempt, error)
	GuestOAuthRoute(ctx context.Context, state, provider string) (string, error)
	CreatePersonalKey(context.Context, Guest, NewKey) (Summary, error)
	RecordGuestUse(context.Context, Guest, Guard) error
	UpdatePersonalConnection(context.Context, Guest, Guard, Change) (Record, error)
	DeletePersonalConnection(context.Context, Guest, Guard) error
	PersonalConnections(context.Context, Guest, Query) (Page, error)
	PersonalConnection(context.Context, Guest, string) (Record, error)
}

// Only a complete bare email may retain its domain. For other identifiers,
// mask the entire suffix, including any apparent domain after an invalid atom.
const atom = "[\\pL\\pN_!#$%&'*+/=?^\x60{|}~-]+"

var bareEmail = regexp.MustCompile("^" + atom + "(?:\\." + atom + ")*@[\\pL\\pN_-]+(?:\\.[\\pL\\pN_-]+)*\\.[\\pL\\pN_-]{2,}$")

func MaskAccount(label *string) *string {
	if label == nil || *label == "" {
		return nil
	}
	identity, suffix := *label, ""
	if bareEmail.MatchString(identity) {
		i := strings.LastIndexByte(identity, '@')
		identity, suffix = identity[:i], identity[i:]
	}
	units := []rune(identity)
	visible := min(2, len(units)-1)
	masked := string(units[:visible]) + strings.Repeat("*", len(units)-visible) + suffix
	return &masked
}

var ErrSecret = errors.New("connection credentials unavailable")
