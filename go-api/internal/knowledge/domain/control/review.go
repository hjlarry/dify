package control

import (
	"errors"
	"strings"
	"time"
)

type Review struct {
	Tenant, Actor, Key string
	At                 time.Time
	Approve, Shadow    bool
}

// An expansion requires a new safe observation, even if the operator
// considers it resolved. Unknown evidence can only be accepted as denied.
func (r Review) NextStatus(kind, prior string, allowed bool) (string, error) {
	if r.Shadow {
		if kind == "expanded" || r.Approve && allowed {
			return "", errors.New("access expansion requires a safe shadow re-evaluation")
		}
		if !r.Approve && kind == "unknown" {
			return "", errors.New("unknown shadow evidence requires fail-closed approval")
		}
	} else {
		approvable := (kind == "unknown_external_access" || kind == "unresolved_subject") && !strings.HasPrefix(r.Key, "owner:")
		if r.Approve != approvable {
			return "", errors.New("invalid resolution for this migration issue")
		}
	}
	if !r.Approve {
		return "resolved", nil
	}
	if prior != "open" && prior != "approved_fail_closed" {
		return "", errors.New("only open decisions may be approved")
	}
	return "approved_fail_closed", nil
}
