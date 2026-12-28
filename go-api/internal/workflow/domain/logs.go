package domain

import (
	"errors"
	"time"
)

var ErrLogAccount = errors.New("log account not found")

type LogFilter struct {
	Tenant, App, Keyword, Account, Session, Status string
	Accounts, EndUsers                             []string
	Before, After                                  time.Time
	Page, Limit                                    int
	Detail                                         bool
}
type LogPage struct {
	Page  int              `json:"page"`
	Limit int              `json:"limit"`
	Total int64            `json:"total"`
	More  bool             `json:"has_more"`
	Data  []map[string]any `json:"data"`
}

var ErrRunCursor = errors.New("last workflow run not found")

type RunFilter struct {
	Principal
	Origin, Status, Last string
	Limit                int
	Chat                 bool
	After                time.Time
}
