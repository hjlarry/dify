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
