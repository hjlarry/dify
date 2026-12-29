package domain

import (
	"maps"
	"slices"

	"github.com/google/uuid"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type AgentInvestigation struct {
	AgentSpaceScope
	ID       string                   `json:"investigation_id"`
	Query    *string                  `json:"query"`
	Answer   string                   `json:"answer"`
	Status   string                   `json:"status"`
	Attempts []knowledge.SpaceAttempt `json:"attempts"`
}

type InvestigationJob struct {
	Child string `json:"agent_call_id,omitempty"`
	AgentSpaceScope
	Control string                `json:"control"`
	Report  knowledge.SpaceReport `json:"report"`
}

// Split isolates evidence by space. A retry of the same report computes the
// same UUIDv5 for each space regardless of the arrival order.
func (r AgentInvestigation) Split() ([]InvestigationJob, error) {
	id, err := uuid.Parse(r.ID)
	if err != nil || r.Query == nil || !knowledge.ValidInvestigation(*r.Query, r.Answer, r.Status) || r.Attempts == nil || len(r.Attempts) > 64 || len(r.Bindings) == 0 || len(r.Bindings) > 10 {
		return nil, knowledge.ErrInvalidReport
	}
	bound := map[string]bool{}
	for _, b := range r.Bindings {
		if !b.Normalize() || bound[b.Control] {
			return nil, knowledge.ErrInvalidReport
		}
		bound[b.Control] = true
	}
	grouped := map[string][]knowledge.SpaceAttempt{}
	for _, a := range r.Attempts {
		control, e1 := uuid.Parse(a.Control)
		command, e2 := uuid.Parse(a.ID)
		if e1 != nil || e2 != nil {
			return nil, knowledge.ErrInvalidReport
		}
		a.Control, a.ID = control.String(), command.String()
		if !bound[a.Control] {
			return nil, knowledge.ErrUnboundSpace
		}
		if a.Receipts == nil {
			a.Receipts = []string{}
		}
		grouped[a.Control] = append(grouped[a.Control], a)
	}
	scope := r.AgentSpaceScope
	scope.Context = AgentContext{AgentCaller: r.Context.AgentCaller, Kind: r.Context.Kind, ModeName: r.Context.ModeName}
	var jobs []InvestigationJob
	for _, control := range slices.Sorted(maps.Keys(grouped)) {
		report := knowledge.SpaceReport{ID: uuid.NewSHA1(id, []byte(control)).String(), Query: *r.Query, Answer: r.Answer, Status: r.Status, Attempts: grouped[control]}
		if !report.Valid(control) {
			return nil, knowledge.ErrInvalidReport
		}
		jobs = append(jobs, InvestigationJob{AgentSpaceScope: scope, Control: control, Report: report})
	}
	return jobs, nil
}
