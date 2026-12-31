package archive

import (
	"errors"
	"testing"
)

func TestArchiveTransition(t *testing.T) {
	data := Snapshot{"workflow_runs": {{"id": "a"}, {"id": "b"}}}
	none := Snapshot{"workflow_runs": nil}
	partial := Snapshot{"workflow_runs": {{"id": "b"}}}
	conflict := Snapshot{"workflow_runs": {{"id": "b", "status": "changed"}, {"id": "a"}}}
	for i, tc := range []struct {
		marks   Marks
		restore bool
		live    Snapshot
		action  Action
		err     error
	}{
		{Marks{}, false, data, DeleteSource, nil},
		{Marks{}, false, partial, DeleteSource, nil},
		{Marks{}, false, conflict, NoChange, ErrDrift},
		{Marks{Deleting: true}, false, none, FinishMarkers, nil},
		{Marks{Deleting: true}, true, none, NoChange, ErrTransition},
		{Marks{Deleted: true}, false, none, NoChange, nil},
		{Marks{Deleted: true}, false, data, NoChange, ErrDrift},
		{Marks{Deleted: true}, true, none, RestoreSource, nil},
		{Marks{Deleted: true}, true, partial, NoChange, ErrDrift},
		{Marks{Deleted: true, Restoring: true}, true, data, FinishMarkers, nil},
		{Marks{Restoring: true}, false, data, NoChange, ErrTransition},
		{Marks{Restoring: true}, true, data, FinishMarkers, nil},
		{Marks{Restored: true}, true, data, NoChange, nil},
		{Marks{}, true, none, NoChange, ErrDrift},
	} {
		action, err := tc.marks.Decide(tc.restore, data, tc.live)
		if action != tc.action || !errors.Is(err, tc.err) {
			t.Fatal(i, action, err)
		}
	}
}
