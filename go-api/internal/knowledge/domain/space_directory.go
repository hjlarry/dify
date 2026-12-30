package domain

import (
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"time"
)

var ErrProductUpstream = identity.Reject(503, "knowledge_fs_upstream_unavailable", "Agent Knowledge Base is unavailable.")

type SpaceFilter struct {
	Tenant, Account, Control, Search string
	Creators, Tags                   []string
	Page, Limit                      int
}

type RegisteredSpace struct {
	ID, Owner, Remote, Key, Role, State, Visibility, Background string
	Version                                                     int64
	Created, Updated                                            time.Time
	Permissions                                                 []commercial.SpacePermission
}

type SpaceLabels struct {
	Tags []SpaceTag
	Apps int64
}

func (s RegisteredSpace) Ready() bool { return s.State == "active" && s.Remote != "" }

func spaceTime(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond() == 0 {
		return t.Format(time.RFC3339)
	}
	return t.Format("2006-01-02T15:04:05.000000Z")
}

func (s RegisteredSpace) Detail(summary Object) Object {
	var remote any
	if s.Remote != "" {
		remote = s.Remote
	}
	status := "not_ready"
	if s.Ready() {
		status = "unavailable"
		if summary != nil {
			status = "available"
		}
	}
	if summary != nil {
		summary["icon_background"] = s.Background
	}
	return Object{"control_space_id": s.ID, "created_at": spaceTime(s.Created), "state": s.State, "visibility": s.Visibility, "owner_account_id": s.Owner,
		"knowledge_space_id": remote, "resource_version": s.Version, "permission_keys": s.Permissions, "technical_status": status, "technical_summary": summary, "updated_at": spaceTime(s.Updated)}
}
