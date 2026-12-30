package domain

import "time"

type TourState struct {
	FirstWorkspace *string  `json:"first_workspace_id"`
	Skipped        bool     `json:"skipped"`
	Completed      []string `json:"completed_task_ids"`
	Enabled        []string `json:"manually_enabled_workspace_ids"`
	Disabled       []string `json:"manually_disabled_workspace_ids"`
	UpdatedAt      *string  `json:"updated_at"`
}

type TourPatch struct {
	Action string
	Task   *string
}

func (p TourPatch) Valid() bool {
	switch p.Action {
	case "skip", "enable_current_workspace", "disable_current_workspace":
		return p.Task == nil
	case "complete_task", "uncomplete_task":
		if p.Task != nil {
			switch *p.Task {
			case "home", "studio", "knowledge", "integration":
				return true
			}
		}
	}
	return false
}

// The active workspace is set by admission. Only an eligible read can
// establish a first workspace, even when a manual change arrived first.
func (s *TourState) Apply(p TourPatch, workspace string) {
	switch p.Action {
	case "skip":
		s.Skipped = true
		s.Enabled = tourIDs(s.Enabled, workspace, false)
	case "complete_task", "uncomplete_task":
		s.Completed = tourIDs(s.Completed, *p.Task, p.Action == "complete_task")
	case "enable_current_workspace", "disable_current_workspace":
		enable := p.Action == "enable_current_workspace"
		if enable {
			s.Skipped = false
		}
		s.Enabled = tourIDs(s.Enabled, workspace, enable)
		s.Disabled = tourIDs(s.Disabled, workspace, !enable)
	}
}

func (s TourState) Result() TourState {
	s.Completed = tourIDs(s.Completed, "", false)
	s.Enabled = tourIDs(s.Enabled, "", false)
	s.Disabled = tourIDs(s.Disabled, "", false)
	return s
}

func tourIDs(ids []string, id string, add bool) []string {
	result := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, v := range ids {
		if !seen[v] && (v != id || add || id == "") {
			result = append(result, v)
			seen[v] = true
		}
	}
	if add && !seen[id] {
		result = append(result, id)
	}
	return result
}

type TourRollout struct {
	StartedAt *time.Time
	Cloud     bool
}
