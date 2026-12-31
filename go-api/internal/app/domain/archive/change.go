package archive

import "errors"

var ErrTransition = errors.New("unfinished workflow archive operation requires reconciliation")

// Marks are the four marker objects written next to a V2 manifest.
// A started marker survives a crash on either side of the database commit.
type Marks struct {
	Deleting, Deleted, Restoring, Restored bool
}

type Action int

const (
	NoChange Action = iota
	FinishMarkers
	DeleteSource
	RestoreSource
)

func (s Snapshot) Empty() bool {
	for _, rows := range s {
		if len(rows) != 0 {
			return false
		}
	}
	return true
}

// Decide permits retries in the original direction. Never restore over
// live changes or delete during an interrupted restore.
func (m Marks) Decide(restore bool, stored, live Snapshot) (Action, error) {
	if restore {
		if m.Deleting && !m.Deleted {
			return NoChange, ErrTransition
		}
		if live.Empty() && m.Deleted {
			return RestoreSource, nil
		}
		if err := stored.CheckLive(live, true); err != nil {
			return NoChange, err
		}
		if m.Deleted || m.Restoring {
			return FinishMarkers, nil
		}
		return NoChange, nil
	}
	if m.Restoring {
		return NoChange, ErrTransition
	}
	if m.Deleted {
		if !live.Empty() {
			return NoChange, ErrDrift
		}
		if m.Deleting || m.Restored {
			return FinishMarkers, nil
		}
		return NoChange, nil
	}
	if err := stored.CheckLive(live, false); err != nil {
		return NoChange, err
	}
	if live.Empty() {
		return FinishMarkers, nil
	}
	return DeleteSource, nil
}

// Change is scoped to one verified bundle. A partial source can only be
// removed, never used as the basis of a restore.
type Change struct {
	CatalogEntry
	IDs          []string
	Data         Snapshot
	Marks        Marks
	Restore, Dry bool
}

func (c Change) Validate() error {
	if c.CatalogID == "" || c.Ref.Bundle != BundleID(c.IDs) || c.Deletion != "" || c.Runs != int64(len(c.IDs)) {
		return ErrScope
	}
	if err := c.Data.Validate(WorkspaceMonth{Tenant: c.Tenant, Period: c.Period}, c.IDs); err != nil {
		return err
	}
	var count int64
	for _, rows := range c.Data {
		count += int64(len(rows))
	}
	if count != c.Rows {
		return ErrDrift
	}
	return c.Data.CheckInactive()
}

func (s Snapshot) CheckInactive() error {
	for _, row := range s["workflow_pauses"] {
		if row["resumed_at"] == nil {
			return ErrTransition
		}
	}
	for _, row := range s["workflow_trigger_logs"] {
		switch row.String("status") {
		case "pending", "queued", "running", "paused", "retrying":
			return ErrTransition
		}
	}
	return nil
}
