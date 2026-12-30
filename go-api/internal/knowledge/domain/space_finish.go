package domain

import (
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// SourceFinish is a wakeup for a single workflow. Configuration, credentials
// and authoritative import markers stay in their original stores.
type SourceFinish struct {
	Tenant, Account, Control string
	Source, Workflow         string
	Attempts                 int
	Receipt                  string `json:"-"`
}

func (f SourceFinish) Valid() bool {
	for _, id := range []string{f.Tenant, f.Account, f.Control} {
		if n, err := uuid.Parse(id); err != nil || n.String() != id {
			return false
		}
	}
	for _, id := range []string{f.Source, f.Workflow} {
		if !validResource(id) || strings.TrimSpace(id) != id || utf8.RuneCountInString(id) > 255 {
			return false
		}
	}
	return f.Attempts >= 0 && f.Attempts <= 300
}

// Replaying the same wakeup while a receipt is live must not reset its
// retry counter. A later manual retry can enqueue it again after settlement.
func (f SourceFinish) ID() string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(strings.Join([]string{"dify-source-finish", f.Tenant, f.Account, f.Control, f.Source, f.Workflow}, "\x00"))).String()
}
