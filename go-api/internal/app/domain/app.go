package domain

import (
	"context"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrMissingSite       = identity.Reject(404, "not_found", "Site not found")
	ErrAccessDenied      = identity.Reject(403, "forbidden", "You may not read or change who opens this app.")
	ErrPublicAccess      = identity.Reject(403, "webapp_public_access_disabled", "This server does not allow web apps with access_mode public.")
	ErrAgentMissing      = identity.Reject(404, "not_found", "Agent not found.")
	ErrAgentNameConflict = identity.Reject(409, "conflict", "Agent name already exists.")
	ErrAgentNotPublished = identity.Reject(409, "agent_not_published", "Publish the Agent before enabling Web App or API access.")
	ErrMissing           = identity.Reject(404, "not_found", "App not found.")
	ErrForbidden         = identity.Reject(403, "forbidden", "You do not have permission to access this resource.")
	ErrInvalid           = identity.Reject(422, "unprocessable_entity", "Invalid application parameters.")
	ErrIcon              = identity.Reject(400, "bad_request", "Invalid icon file.")
	ErrMaxKeys           = identity.Reject(400, "max_keys_exceeded", "Cannot create more than 10 API keys for this resource type.")
	ErrKeyMissing        = identity.Reject(404, "not_found", "API key not found.")
	ErrDeployed          = identity.Reject(409, "app_in_use", "The app is deployed, or being deployed, to one or more environments. Undeploy it from every environment before deleting the app.")
	ErrDeployment        = identity.Reject(503, "app_deploy_unavailable", "Cannot verify the deployment status of this resource right now. Please try again later.")
	ErrQuota             = identity.Reject(403, "forbidden", "The number of apps has reached the limit of your subscription.")
)

type Scope struct{ Tenant, Account, App, Agent string }
type Metadata struct {
	ImportID       string  `json:"-" yaml:"-"` // Allocated only by trusted import paths, never from a DSL.
	HoldAccess     bool    `json:"-" yaml:"-"` // Create offline until Enterprise confirms the WebApp access mode.
	Name           string  `json:"name"`
	Mode           string  `json:"mode"`
	Description    string  `json:"description"`
	Icon           *string `json:"icon"`
	IconType       *string `json:"icon_type"`
	IconBackground *string `json:"icon_background"`
	AnswerIcon     bool    `json:"use_icon_as_answer_icon"`
	MaxActive      *int32  `json:"max_active_requests,omitempty"`
}

func (m Metadata) Validate(create bool) error {
	if m.Name == "" || utf8.RuneCountInString(m.Name) > 255 || utf8.RuneCountInString(m.Description) > 400 {
		return ErrInvalid
	}
	if create {
		switch m.Mode {
		case "chat", "agent-chat", "workflow", "advanced-chat":
		default:
			return ErrInvalid
		}
	}
	return ValidateIcon(m.IconType, m.Icon, m.IconBackground)
}

func ValidateIcon(kind, icon, background *string) error {
	if kind != nil && *kind != "image" && *kind != "emoji" && *kind != "link" {
		return ErrInvalid
	}
	if icon != nil && (utf8.RuneCountInString(*icon) > 255 || kind != nil && *kind == "image" && *icon != "" && uuid.Validate(*icon) != nil) {
		return ErrIcon
	}
	if background != nil && utf8.RuneCountInString(*background) > 255 {
		return ErrInvalid
	}
	return nil
}

type Patch struct {
	Name, Description, IconType, Icon, IconBackground *string
	UpdateIcon                                        bool
	AnswerIcon                                        *bool
	MaxActive                                         *int32
}

type Filter struct {
	CallKind                                    string
	AllowExternalCalls, ManageExternal          bool
	Mode, Sort, Search                          string
	Starred, APIEnabled, OnlyMine, Unrestricted bool
	Published                                   *bool
	Creators, Tags, Permitted                   []string
	Page, Limit                                 int
}

type EnterpriseEndpoints struct {
	Web, API *string
	Webhook  string
}

type EnterpriseFilter struct {
	Workspaces, Modes []string
	Search, Ordering  string
	Page, Limit       int
}

type View map[string]any
type Page struct {
	Page    int    `json:"page"`
	Limit   int    `json:"limit"`
	Total   int64  `json:"total"`
	HasMore bool   `json:"has_more"`
	Data    []View `json:"data"`
}

type Key struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Token    string   `json:"token"`
	Datasets []string `json:"dataset_ids"`
	Spaces   []string `json:"knowledge_space_ids"`
	Created  int64    `json:"created_at"`
	LastUsed *int64   `json:"last_used_at"`
}

type Store interface {
	ExternalStore
	EnterpriseExportScope(ctx context.Context, app, version string) (Scope, error)
	EnterpriseApps(ctx context.Context, filter EnterpriseFilter) (Page, error)
	EnterpriseApp(ctx context.Context, id string, endpoints EnterpriseEndpoints) (View, error)
	connection.Store
	migration.Catalog
	GuestPublication(ctx context.Context, guest connection.Guest, requested, conversation string) (GuestPublication, error)
	archive.Index
	archive.Queue
	ClassicRevision(context.Context, Scope) (ClassicRevision, error)
	ConvertChat(context.Context, Scope, ChatConversion) (ConvertedChat, error)
	SaveClassicRevision(context.Context, Scope, ClassicRevision, ClassicModel) error
	ChatLogs(context.Context, Scope, ChatLogFilter) (Page, error)
	ChatLog(context.Context, Scope, string, string) (View, error)
	LogIdentities(ctx context.Context, scope Scope, surface, mode, keyword string) ([]View, error)
	ConsoleMode(context.Context, Scope) (string, error)
	Statistics(context.Context, Scope, string, StatisticRange) ([]StatisticDay, error)
	Roster
	WriteSettings(ctx context.Context, scope Scope, change SettingsChange) (OpenSettings, error)
	OpenSettings(ctx context.Context, scope Scope, mode string) (OpenSettings, error)
	ExternalApps(context.Context, []commercial.ExternalApp) ([]OpenApp, error)
	OpenApps(context.Context, OpenAppsFilter) ([]OpenApp, int, error)
	ExportResults
	Deletions
	Tracing
	SharedSite(context.Context, identity.WebApp) (Site, error)
	PublicAppInfo(ctx context.Context, tenant, app string) (View, error)
	SiteByApp(ctx context.Context, tenant, app string) (Site, error)
	TakeWebRequest(ctx context.Context, key string, limit, window int) (bool, error)
	ServiceDefinition(context.Context, identity.ServiceSubject) (WebDefinition, error)
	PluginApp(context.Context, string, string) (identity.ServiceSubject, error)
	PluginDefinition(context.Context, identity.ServiceSubject) (WebDefinition, error)
	SharedDefinition(context.Context, identity.WebApp) (WebDefinition, error)
	ToolIcons(ctx context.Context, tenant string, ids []string) (map[string]any, error)
	ConnectionRevision(ctx context.Context, tenant, app, snapshot string) (string, error)
	LoadConnectionRevision(ctx context.Context, tenant, app, revision string) (connection.Contract, error)
	MCPServers
	Triggers
	Transfers
	Tags
	Workflows
	Create(context.Context, Scope, Metadata, *Draft) (string, error)
	Update(context.Context, Scope, Patch) error
	Remove(context.Context, Scope) error
	WorkspaceCleanupApps(ctx context.Context, tenant string) ([]string, error)
	RemoveWorkspaceApp(ctx context.Context, tenant, id string) error
	RetireWorkspaceAgents(ctx context.Context, tenant string) error
	Star(context.Context, Scope, bool) error
	Read(context.Context, Scope, Filter) (Page, error)
	AgentApplication(ctx context.Context, tenant, agent string) (string, error)
	Keys(context.Context, Scope) ([]Key, error)
	CreateKey(context.Context, Scope) (Key, error)
	EnsureMigrationKey(context.Context, Scope) (bool, error)
	DeleteKey(context.Context, Scope, string) error
}
