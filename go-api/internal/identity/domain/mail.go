package domain

import (
	"context"
	"time"
)

// The delivery ID is independent of the link or code in the email. Only the
// short-lived payload contains the message. Queue indexes may outlive it.
type AccountMail struct {
	Inner      *InnerMail       `json:"inner,omitempty"`
	Export     *LogExportNotice `json:"export,omitempty"`
	ID         string           `json:"id"`
	To         string           `json:"to"`
	Subject    string           `json:"subject"`
	HTML       string           `json:"html"`
	Token      string           `json:"token,omitempty"`
	TokenType  string           `json:"token_type,omitempty"`
	Invitation string           `json:"invitation,omitempty"`
	Attempts   int              `json:"attempts"`
	Lease      string           `json:"-"`
}

type InnerMail struct {
	To            []string       `json:"to"`
	Subject       string         `json:"subject"`
	Body          string         `json:"body"`
	Substitutions map[string]any `json:"substitutions,omitempty"`
}
type InnerMailSender interface {
	SendMany(ctx context.Context, id string, recipients []string, subject, html string) error
}

type MailQueue interface {
	QueueAccountMail(context.Context, AccountMail, time.Duration) error
	ClaimAccountMail(context.Context) (AccountMail, bool, error)
	SettleAccountMail(context.Context, AccountMail, time.Duration) error
}

type MailSender interface {
	Send(ctx context.Context, id, to, subject, html string) error
}

// Keep the Console path and requester ID in the queue. Resolve the
// recipient and language at delivery, and never email a signed file URL.
type LogExportNotice struct {
	Account string    `json:"account"`
	AppName string    `json:"app_name"`
	Path    string    `json:"path"`
	Expires time.Time `json:"expires"`
}

// A single localized line in the workspace owner's weekly notification.
type DisabledDocuments struct {
	Dataset string
	Count   int
}
