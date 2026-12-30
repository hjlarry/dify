package domain

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Rejection contains only public, stable API errors. Storage and transport
// errors never pass through to the caller.
type Rejection struct {
	Status        int
	Code, Message string
}

func (e *Rejection) Error() string                       { return e.Message }
func Reject(status int, code, message string) *Rejection { return &Rejection{status, code, message} }

var (
	ErrNoBearer           = Reject(401, "unauthorized", "Authorization header must be provided and start with 'Bearer'")
	ErrInvalidKey         = Reject(401, "unauthorized", "Access token is invalid")
	ErrInvalidResourceKey = Reject(401, "unauthorized", "Resource access token is invalid.")
	ErrAppScope           = Reject(403, "forbidden", "Resource access token is not allowed to access this app.")
	ErrAmbiguousApp       = Reject(400, "bad_request", "App ID is required when a resource access token is bound to multiple apps.")
	ErrAppMissing         = Reject(403, "app_not_found", "The app no longer exists.")
	ErrAppBroken          = Reject(400, "app_unavailable", "App unavailable, please check your app configurations.")
	ErrAppAuth            = Reject(403, "forbidden", "Service API end-user access is unavailable for apps that require EndUser authentication.")
	ErrUnavailable        = errors.New("identity storage unavailable")
)

type ServiceSubject struct {
	TenantID, AppID, CredentialID         string
	ResourceToken                         bool
	Mode, Name, WorkflowID, ModelConfigID string
	MaxActiveRequests                     *int32
	OwnerID, EndUserID, SessionID         string
}

type ServiceKey struct {
	Token, AppID string
}

type AppUsers interface {
	TriggerUser(ctx context.Context, tenant, app, session string) (ServiceSubject, error)
	MCPUser(ctx context.Context, tenant, app, session, client string) (ServiceSubject, error)
}

type ServiceEndUser struct {
	ID, Tenant, App, Type, Session string
	ExternalID, Name               *string
	Anonymous                      bool
	Created, Updated               time.Time
}

var ErrEndUserMissing = Reject(404, "end_user_not_found", "End user not found.")

type PluginUsers interface {
	PluginUser(context.Context, ServiceSubject, string) (ServiceSubject, error)
}

type ServiceStore interface {
	PluginUsers
	EndUser(context.Context, ServiceSubject, string) (ServiceEndUser, error)
	AppUsers
	Resolve(context.Context, ServiceKey, bool) (ServiceSubject, error)
	Provision(context.Context, ServiceKey, ServiceSubject, string) (ServiceSubject, error)
}

func Bearer(header string) string {
	fields := strings.FieldsFunc(header, func(r rune) bool { return r == ' ' || r == '\t' })
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return ""
	}
	return fields[1]
}

func SessionID(user string, required bool) (string, error) {
	if user == "" {
		if required {
			return "", Reject(400, "invalid_param", "Arg user must be provided.")
		}
		return "DEFAULT-USER", nil
	}
	if !utf8.ValidString(user) || strings.ContainsRune(user, 0) || utf8.RuneCountInString(user) > 255 {
		return "", Reject(400, "invalid_param", "Invalid user identifier.")
	}
	return user, nil
}

// CheckServiceGraph applies equally to the live publication and pinned versions.
// Service keys carry no personal tool authorization.
func CheckServiceGraph(graph string) error {
	var root map[string]any
	if json.Unmarshal([]byte(graph), &root) != nil || root == nil {
		return ErrAppBroken
	}
	raw, ok := root["nodes"]
	if !ok {
		return nil
	}
	nodes, ok := raw.([]any)
	if !ok {
		return ErrAppBroken
	}
	for _, item := range nodes {
		n, _ := item.(map[string]any)
		data, _ := n["data"].(map[string]any)
		if n["type"] != "custom-note" && data["type"] == "tool" && data["credential_source"] == "end_user" {
			return ErrAppAuth
		}
	}
	return nil
}

type serviceContextKey struct{}

func WithService(ctx context.Context, subject ServiceSubject) context.Context {
	return context.WithValue(ctx, serviceContextKey{}, subject)
}
func Service(ctx context.Context) (ServiceSubject, bool) {
	s, ok := ctx.Value(serviceContextKey{}).(ServiceSubject)
	return s, ok
}
