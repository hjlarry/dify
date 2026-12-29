package domain

type Query struct {
	Page, Limit int
	Keyword     string
	Tags        []string
}

type List struct {
	Data  []Skill `json:"data"`
	Page  int     `json:"page"`
	Limit int     `json:"limit"`
	Total int     `json:"total"`
	More  bool    `json:"has_more"`
}

type Tag struct {
	Name  string `json:"tag"`
	Count int32  `json:"count"`
}

type Metadata struct {
	Display  *string  `json:"display_name"`
	Icon     *string  `json:"icon"`
	Tags     []string `json:"tags"`
	Expected *int64   `json:"expected_updated_at"`
}

var (
	ErrMissing = &Failure{Status: 404, Code: "skill_not_found", Message: "skill not found", Details: map[string]any{}}
	ErrTaken   = Fail("skill_name_conflict", "skill name already exists")
	ErrLimit   = Fail("skill_limit_exceeded", "workspace skill limit exceeded")
)

func (s Skill) CheckRevision(expected *int64) error {
	if expected != nil && s.Updated != *expected {
		return &Failure{Status: 409, Code: "skill_conflict", Message: "skill has been modified by another user", Details: map[string]any{"expected_updated_at": *expected, "current_updated_at": s.Updated}}
	}
	return nil
}
