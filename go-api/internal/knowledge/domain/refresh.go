package domain

import "encoding/json"

type IndexNode struct {
	ID, Node, Hash, Content, Status string
	Enabled                         bool
}

type IndexSegment struct {
	IndexNode
	Keywords, Files     []string
	Children, Summaries []IndexNode
}

type IndexWork struct {
	Index            Index
	Source           IndexSource
	Segments         []IndexSegment
	Initial, Current bool
}

func (w IndexWork) Publish(seg IndexSegment) bool {
	if !w.Current || !w.Source.Enabled || w.Source.Archived || w.Source.Paused || !seg.Enabled {
		return false
	}
	return seg.Status == "completed" || w.Initial && (seg.Status == "indexing" || seg.Status == "waiting")
}

type IndexUpdate struct {
	RefreshUsage bool
	Drop         []string
	Terms        map[string][]string
	Elapsed      float64
}

func (j Job) Report() (*ImportReport, error) {
	if j.Details["job_id"] == nil {
		return nil, nil
	}
	raw, err := json.Marshal(j.Details["report"])
	var report ImportReport
	if err != nil || json.Unmarshal(raw, &report) != nil || report.Success < 1 {
		return nil, ErrImport
	}
	return &report, nil
}
