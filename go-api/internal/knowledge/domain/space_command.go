package domain

import (
	"errors"
	"time"
)

var ErrLifecycleLease = errors.New("KnowledgeFS lifecycle ownership changed")

type LifecycleCommand struct {
	LifecycleBinding
	ID, Worker, Operation string
	Expires               time.Time
	Attempt, Schema       int
	Payload               []byte
	Target                LifecycleTarget
}

type LifecycleTarget struct {
	State, OperationID, Remote, ProvisioningKey string
	Revision                                    int64
	DeleteStatus                                string
	Unattempted                                 bool
}

func (t LifecycleTarget) Deleted(remote string, confirmed bool) bool {
	if t.Remote == "" || t.Remote != remote || t.OperationID == "" || t.DeleteStatus == "" {
		return false
	}
	return t.State == "deleted" && t.DeleteStatus == "succeeded" || confirmed && t.State == "deleting"
}

// A remote receipt and the outbox acknowledgement are committed together.
// Code is populated only when another attempt is required.
type LifecycleResult struct {
	Provision       *RemoteSpace
	Deletion        *DeletionProgress
	CancelProvision bool
	RemoteAbsent    bool
	RemoteDeleted   bool
	Code, Message   string
}

func (c LifecycleCommand) RetrySeconds() int32 {
	return 1 << min(8, max(0, c.Attempt))
}

type SpaceRepair struct {
	Tenant, Control, ProvisioningKey, State, OperationID string
	Version                                              int64
}
