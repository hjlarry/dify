package domain

import "context"

var (
	ErrWebMissing = Reject(404, "app_not_found", "App not found.")
	ErrWebUser    = Reject(404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
	ErrWebLogin   = Reject(401, "web_sso_auth_required", "Web app authentication required.")
	ErrWebPolicy  = Reject(503, "web_app_access_unavailable", "Web app access service is unavailable.")
)

// WebApp is the active site and its current published version. Tenant and App
// come from the site lookup, never a user-supplied workspace identifier.
type WebApp struct {
	Site, Code, Tenant, App, Mode, Name, Workflow, ModelConfig string
	ShowSteps                                                  bool
}

type WebSubject struct {
	WebApp
	User, Session string
	Linked        bool
}

type WebStore interface {
	WebPublication(ctx context.Context, code, app, visitor string) (WebSubject, error)
	IssueVisitor(ctx context.Context, site WebApp, session string) (WebSubject, error)
}

type webKey struct{}

func WithWeb(ctx context.Context, subject WebSubject) context.Context {
	return context.WithValue(ctx, webKey{}, subject)
}
func Web(ctx context.Context) (WebSubject, bool) {
	v, ok := ctx.Value(webKey{}).(WebSubject)
	return v, ok
}
