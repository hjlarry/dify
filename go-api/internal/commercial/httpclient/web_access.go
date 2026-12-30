package httpclient

import (
	"context"
	"maps"
	"net/url"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func (e *enterpriseClient) WebAppSubjects(ctx context.Context, app string) (commercial.WebSubjects, error) {
	var out commercial.WebSubjects
	if !e.enterprise || app == "" {
		return out, errScope
	}
	var data struct {
		Groups []struct {
			ID, Name  *string
			GroupSize *int
		}
		Members []struct{ ID, Name, Email, Avatar *string }
	}
	if err := e.main.request(ctx, "GET", "/webapp/subjects", url.Values{"appId": {app}}, nil, nil, &data); err != nil {
		return out, err
	}
	if data.Groups == nil || data.Members == nil {
		return out, errResponse
	}
	out.Groups = make([]commercial.WebGroup, len(data.Groups))
	out.Members = make([]commercial.WebMember, len(data.Members))
	for i, g := range data.Groups {
		if g.ID == nil || g.Name == nil || g.GroupSize == nil {
			return commercial.WebSubjects{}, errResponse
		}
		out.Groups[i] = commercial.WebGroup{ID: *g.ID, Name: *g.Name, Size: *g.GroupSize}
	}
	for i, m := range data.Members {
		if m.ID == nil || m.Name == nil || m.Email == nil || m.Avatar == nil {
			return commercial.WebSubjects{}, errResponse
		}
		out.Members[i] = commercial.WebMember{ID: *m.ID, Name: *m.Name, Email: *m.Email, Avatar: *m.Avatar}
	}
	return out, nil
}

// InitializeWebAppAccess is only for a new app without existing members or
// groups. The 1.21.1 initial_access service sets just the mode, including on
// Enterprise versions predating the subjects API.
func (e *enterpriseClient) InitializeWebAppAccess(ctx context.Context, app, mode string) error {
	if !e.enterprise || app == "" || !(commercial.WebAccess{Mode: mode}).Known() {
		return errScope
	}
	return e.writeWebAppAccess(ctx, map[string]any{"appId": app, "accessMode": mode})
}

func (e *enterpriseClient) writeWebAppAccess(ctx context.Context, body map[string]any) error {
	return e.main.request(ctx, "POST", "/webapp/access-mode", nil, nil, body, &struct{}{})
}

func (e *enterpriseClient) SetWebAppAccess(ctx context.Context, app string, a commercial.WebAccess) error {
	if !e.enterprise || app == "" || !a.Known() {
		return errScope
	}
	type subject struct {
		ID   string `json:"subjectId"`
		Kind string `json:"subjectType"`
	}
	var subjects []subject
	want := map[subject]bool{}
	for _, g := range a.Groups {
		subjects = append(subjects, subject{g, "group"})
	}
	for _, u := range a.Members {
		subjects = append(subjects, subject{u, "account"})
	}
	body := map[string]any{"appId": app, "accessMode": a.Mode}
	if len(subjects) > 0 {
		for _, v := range subjects {
			if v.ID == "" {
				return errScope
			}
			want[v] = true
		}
		body["subjects"] = subjects
	}
	// Older enterprise servers only store the mode, silently ignoring
	// subjects. Require a working subjects endpoint before a private edit.
	if a.Mode == "private" {
		if _, err := e.WebAppSubjects(ctx, app); err != nil {
			return err
		}
	}
	if err := e.writeWebAppAccess(ctx, body); err != nil {
		return err
	}
	if a.Mode == "private" {
		actual, err := e.WebAppSubjects(ctx, app)
		if err != nil {
			return err
		}
		got := map[subject]bool{}
		for _, g := range actual.Groups {
			got[subject{g.ID, "group"}] = true
		}
		for _, m := range actual.Members {
			got[subject{m.ID, "account"}] = true
		}
		if !maps.Equal(got, want) {
			return errResponse
		}
	}
	return nil
}

func (e *enterpriseClient) CleanupWebApp(ctx context.Context, app string) error {
	if !e.enterprise || app == "" {
		return errScope
	}
	return e.main.request(ctx, "DELETE", "/webapp/clean", url.Values{"appId": {app}}, nil, nil, &struct{}{})
}
