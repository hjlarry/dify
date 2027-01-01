package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime configuration for go-api and go-worker.
type Config struct {
	ExternalAgents     ExternalAgents
	CommunityTelemetry CommunityTelemetry
	Console
	GuestCleanup                          GuestCleanup
	SpaceBackground                       SpaceBackground
	SpaceLifecycle                        SpaceLifecycle
	HTTPAddr                              string
	TrustForwarded                        bool
	TrustedProxyCIDRs                     string
	DatabaseURL                           string
	RedisURL                              string
	SecretKey                             string
	EngineRouteKey                        string
	PasswordPepper                        string
	TriggerURL                            string
	WebhookBodyLimit                      int
	WebFormRequests, WebFormWindowSeconds int
	PluginDaemonURL                       string
	EndpointURLTemplate                   string
	ToolIncludes, ToolExcludes            []string
	ToolIconCacheSeconds                  int
	PluginRemoteHost                      string
	PluginRemotePort                      int
	PluginMaxPackageSize                  int
	PluginMaxBundleSize                   int
	MarketplaceAPIURL                     string
	DefaultPluginIDs                      []string
	DefaultModels                         string
	PluginDaemonKey                       string
	PluginInnerKey                        string
	SwaggerEnabled                        bool
	SwaggerPath                           string
	InnerAPI                              bool
	InnerAPIKey                           string
	AgentShellEnabled                     bool
	Tracing                               Tracing
	AgentMeteringEnabled                  bool
	AgentMeteringProject                  string
	AgentMeteringStart                    string
	MeteringInterval                      time.Duration
	SpaceCapabilities                     bool
	SpaceInsecureHTTP                     bool
	PluginDaemonTimeout                   time.Duration
	SandboxURL                            string
	SandboxAPIKey                         string
	EncryptDatasetIDs                     bool
	BillingEnabled                        bool
	BillingAPIURL                         string
	BillingQuotaAPIURL                    string
	NetworkAccessAPIURL                   string
	BillingAPISecretKey                   string
	EnterpriseEnabled                     bool
	RBACEnabled                           bool
	AgentPackageBytes, AgentManifestBytes int64
	AgentPackageEntries                   int
	AgentPackageTools                     int
	SkillMaxEntries                       int
	SkillMaxBytes                         int64
	SkillMaxReadme                        int64
	RBACAppAutoInclude                    bool
	RBACAgentAutoInclude                  bool
	RBACDatasetAutoInclude                bool
	DatasetOperators                      bool
	EnterpriseAPIURL                      string
	EnterpriseRBACAPIURL                  string
	EnterpriseAPISecret                   string
	PluginManagerURL                      string
	PluginManagerSecret                   string
	DisableRuntimeCredentialCheck         bool
	SaaSGRPCAddr                          string // Phase 2 optional unified gRPC transport
	EnterpriseGRPCAddr                    string // Phase 2 optional unified gRPC transport
	Edition                               string // "COMMUNITY" | "CLOUD" | "ENTERPRISE"

	SchedulePoller                     bool
	SchedulePollInterval               time.Duration
	ScheduleBatch, ScheduleMaxDispatch int
	ShutdownTimeout                    time.Duration
}

// LoadFromEnv loads configuration from process environment variables with safe local defaults.
func LoadFromEnv() Config {
	edition := envOr("DEPLOYMENT_EDITION", "COMMUNITY")
	remotePort, _ := strconv.Atoi(strings.TrimSpace(envOr("PLUGIN_REMOTE_INSTALL_PORT", "5003")))
	billingURL := envOr("BILLING_API_URL", "")
	enterpriseURL := envOr("ENTERPRISE_API_URL", "")
	return Config{
		ExternalAgents:       loadExternalAgents(),
		GuestCleanup:         loadGuestCleanup(),
		SpaceBackground:      loadSpaceBackground(),
		SpaceLifecycle:       loadSpaceLifecycle(),
		Console:              loadConsole(edition),
		HTTPAddr:             envOr("GO_API_ADDR", ":5001"),
		TrustForwarded:       envBool("RESPECT_XFORWARD_HEADERS_ENABLED", false),
		TrustedProxyCIDRs:    os.Getenv("NETWORK_ACCESS_TRUSTED_PROXY_CIDRS"),
		DatabaseURL:          envOr("DATABASE_URL", ""),
		RedisURL:             envOr("REDIS_URL", ""),
		SecretKey:            envOr("SECRET_KEY", ""),
		EngineRouteKey:       strings.TrimSpace(os.Getenv("DIFY_ENGINE_ROUTE_KEY")),
		PasswordPepper:       envOr("PASSWORD_PEPPER", ""),
		PluginMaxBundleSize:  envIntOr("PLUGIN_MAX_BUNDLE_SIZE", 180<<20),
		PluginMaxPackageSize: envIntOr("PLUGIN_MAX_PACKAGE_SIZE", 15<<20),
		DefaultPluginIDs:     defaultPluginIDs(),
		DefaultModels:        os.Getenv("NEW_USER_DEFAULT_MODELS"),
		MarketplaceAPIURL:    envOr("MARKETPLACE_API_URL", "https://marketplace.dify.ai"),
		TriggerURL:           envOr("TRIGGER_URL", "http://localhost:5001"),
		WebFormRequests:      envIntOr("WEB_FORM_SUBMIT_RATE_LIMIT_MAX_ATTEMPTS", 30),
		WebFormWindowSeconds: envIntOr("WEB_FORM_SUBMIT_RATE_LIMIT_WINDOW_SECONDS", 60),
		WebhookBodyLimit:     envIntOr("WEBHOOK_REQUEST_BODY_MAX_SIZE", 10<<20),
		ToolIncludes:         envNames("POSITION_TOOL_INCLUDES"),
		ToolExcludes:         envNames("POSITION_TOOL_EXCLUDES"),
		ToolIconCacheSeconds: envIntOr("TOOL_ICON_CACHE_MAX_AGE", 3600),
		PluginRemoteHost:     envOr("PLUGIN_REMOTE_INSTALL_HOST", "localhost"),
		PluginRemotePort:     remotePort,
		PluginDaemonURL:      envOr("PLUGIN_DAEMON_URL", "http://127.0.0.1:5002"),
		EndpointURLTemplate:  envOr("ENDPOINT_URL_TEMPLATE", "http://localhost:5002/e/{hook_id}"),
		PluginDaemonKey:      envOr("PLUGIN_DAEMON_KEY", ""),
		PluginInnerKey:       os.Getenv("INNER_API_KEY_FOR_PLUGIN"),
		SwaggerEnabled:       envBool("SWAGGER_UI_ENABLED", true),
		SwaggerPath:          envOr("SWAGGER_UI_PATH", "/swagger-ui.html"),
		InnerAPI:             envBool("INNER_API", false),
		InnerAPIKey:          os.Getenv("INNER_API_KEY"),
		AgentShellEnabled:    envBool("AGENT_SHELL_ENABLED", true),
		Tracing:              loadTracing(),
		AgentMeteringEnabled: envBool("AGENT_SANDBOX_METERING_ENABLED", false),
		AgentMeteringProject: strings.TrimSpace(os.Getenv("AGENT_SANDBOX_METERING_PROJECT_ID")),
		AgentMeteringStart:   os.Getenv("AGENT_SANDBOX_METERING_START_AT"),
		MeteringInterval:     meteringInterval(),
		SpaceCapabilities:    envBool("KNOWLEDGE_FS_CAPABILITY_V2_ENABLED", false),
		SpaceInsecureHTTP:    envBool("KNOWLEDGE_FS_ALLOW_INSECURE_HTTP", false) || !strings.EqualFold(strings.TrimSpace(envOr("DEPLOY_ENV", "PRODUCTION")), "production"),
		PluginDaemonTimeout:  time.Duration(envIntOr("PLUGIN_DAEMON_TIMEOUT", 600)) * time.Second,
		SandboxURL:           envOr("CODE_EXECUTION_ENDPOINT", "http://127.0.0.1:8194"),
		SandboxAPIKey:        envOr("CODE_EXECUTION_API_KEY", ""),
		EncryptDatasetIDs:    envBool("DSL_EXPORT_ENCRYPT_DATASET_ID", true),
		BillingEnabled:       edition == "CLOUD",
		BillingAPIURL:        billingURL,
		NetworkAccessAPIURL:  strings.TrimSpace(os.Getenv("NETWORK_ACCESS_API_URL")),
		BillingQuotaAPIURL:   envOr("BILLING_QUOTA_API_URL", billingURL),
		BillingAPISecretKey:  envOr("BILLING_API_SECRET_KEY", ""),
		EnterpriseEnabled:    edition == "ENTERPRISE",
		RBACEnabled:          envBool("RBAC_ENABLED", false),
		DatasetOperators:     envBool("DATASET_OPERATOR_ENABLED", false),
		EnterpriseAPIURL:     enterpriseURL,
		EnterpriseRBACAPIURL: envOr("ENTERPRISE_RBAC_API_URL", enterpriseURL),
		EnterpriseAPISecret:  envOr("ENTERPRISE_API_SECRET_KEY", ""),
		PluginManagerURL:     envOr("ENTERPRISE_PLUGIN_MANAGER_API_URL", ""),
		PluginManagerSecret:  envOr("ENTERPRISE_PLUGIN_MANAGER_API_SECRET_KEY", ""),
		SaaSGRPCAddr:         envOr("SAAS_GRPC_ADDR", ""),
		EnterpriseGRPCAddr:   envOr("ENTERPRISE_GRPC_ADDR", ""),
		CommunityTelemetry:   communityTelemetry(edition),
		Edition:              edition,
		SchedulePoller:       envBool("ENABLE_WORKFLOW_SCHEDULE_POLLER_TASK", true),
		SchedulePollInterval: time.Duration(envIntOr("WORKFLOW_SCHEDULE_POLLER_INTERVAL", 1)) * time.Minute,
		ScheduleBatch:        envIntOr("WORKFLOW_SCHEDULE_POLLER_BATCH_SIZE", 100),
		ScheduleMaxDispatch:  envIntOr("WORKFLOW_SCHEDULE_MAX_DISPATCH_PER_TICK", 0),
		ShutdownTimeout:      time.Duration(envIntOr("SHUTDOWN_TIMEOUT_SECONDS", 15)) * time.Second,

		DisableRuntimeCredentialCheck: edition == "ENTERPRISE" && envBool("ENTERPRISE_DISABLE_RUNTIME_CREDENTIAL_CHECK", false),

		AgentPackageBytes:      int64(envIntOr("AGENT_PACKAGE_MAX_BYTES", 512<<20)),
		AgentManifestBytes:     int64(envIntOr("AGENT_PACKAGE_MAX_MANIFEST_BYTES", 5<<20)),
		AgentPackageTools:      envIntOr("APP_PACKAGE_MAX_WORKFLOW_TOOLS", 20),
		AgentPackageEntries:    envIntOr("AGENT_PACKAGE_MAX_ENTRIES", 5000),
		SkillMaxEntries:        envIntOr("SKILL_PACKAGE_MAX_ENTRIES", 5000),
		SkillMaxBytes:          int64(envIntOr("SKILL_PACKAGE_MAX_UNCOMPRESSED_BYTES", 200<<20)),
		SkillMaxReadme:         int64(envIntOr("SKILL_PACKAGE_MAX_SKILL_MD_BYTES", 1<<20)),
		RBACAppAutoInclude:     envBool("RBAC_APP_AUTO_INCLUDE_WORKSPACE_MEMBERS", true),
		RBACAgentAutoInclude:   envBool("RBAC_AGENT_AUTO_INCLUDE_WORKSPACE_MEMBERS", true),
		RBACDatasetAutoInclude: envBool("RBAC_DATASET_AUTO_INCLUDE_WORKSPACE_MEMBERS", false),
	}
}

func defaultPluginIDs() []string {
	var ids []string
	seen := make(map[string]bool)
	for _, raw := range strings.Split(os.Getenv("NEW_USER_DEFAULT_PLUGIN_IDS"), ",") {
		id := strings.TrimSpace(raw)
		if id != "" && !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	return ids
}

func envNames(key string) []string {
	return strings.FieldsFunc(os.Getenv(key), func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' })
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}

func meteringInterval() time.Duration {
	n, err := strconv.ParseInt(strings.TrimSpace(envOr("AGENT_SANDBOX_METERING_INTERVAL_SECONDS", "60")), 10, 32)
	if err != nil || n < 1 {
		return 0
	}
	return time.Duration(n) * time.Second
}

func oauthDays(key string, fallback int) time.Duration {
	days, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key)))
	if err != nil {
		days = fallback
	}
	return time.Duration(min(365, max(days, 1))) * 24 * time.Hour
}

func envIntOr(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

type Tracing struct {
	MaxSpans, MaxBytes, BatchMaxBytes int
	Wait, Lease                       time.Duration
	MaxAttempts, RetentionDays        int
	Reconcile                         bool
}

func loadTracing() Tracing {
	return Tracing{
		MaxSpans:      envIntOr("OPS_AGENT_TRACE_MAX_SPANS", 4096),
		MaxBytes:      envIntOr("OPS_AGENT_TRACE_MAX_BYTES", 16777216),
		BatchMaxBytes: envIntOr("OPS_AGENT_TRACE_BATCH_MAX_BYTES", 2097152),
		Wait:          time.Duration(envIntOr("OPS_AGENT_TRACE_COLLECTION_TIMEOUT", 180)) * time.Second,
		Lease:         time.Duration(envIntOr("OPS_AGENT_TRACE_EXPORT_LEASE_SECONDS", 120)) * time.Second,
		MaxAttempts:   envIntOr("OPS_AGENT_TRACE_MAX_ATTEMPTS", 8),
		RetentionDays: envIntOr("OPS_AGENT_TRACE_RETENTION_DAYS", 7),
		Reconcile:     envBool("ENABLE_APPLICATION_TRACE_RECONCILE_TASK", true),
	}
}

type Console struct {
	GitHubClientID, GitHubClientSecret, GoogleClientID, GoogleClientSecret                     string
	DeployEnv                                                                                  string
	CreatorsURL, CreatorsOAuthClient                                                           string
	LicenseExpiryNotice                                                                        bool
	CheckUpdateURL                                                                             string
	TourStartedAt                                                                              *time.Time
	DisableOpenAPI, DisableBearer, DisableOpenMCP                                              bool
	DisableKnowledgeMCP, DisableOAuthRegistration                                              bool
	DeviceStartsPerIP, DeviceApprovalsPerSession                                               int
	KnownDeviceClients                                                                         string
	OAuthDeviceTTL                                                                             time.Duration
	OAuthRefreshTTL                                                                            time.Duration
	MCPClientMetadataHosts                                                                     string
	MCPRegistrationPerIP, MCPRegistrationGlobal                                                int
	OpenAPIPerMinute, OpenMCPResultLimit                                                       int
	ConsoleOrigins, WebOrigins, OpenAPIOrigins                                                 string
	ExploreBanner, Skill, KnowledgeFS, PointAndTalk                                            bool
	EndUserAuth, WebappAccountLogin, AnonymousEndUserAuth, ReplaceLogo, Education              bool
	ConsoleWebURL, ConsoleAPIURL, AppWebURL, ServiceAPIURL, CookieDomain, FilesURL             string
	RedisPrefix, StoragePath, InitPassword, EmailLocales, AdminAPIKey, MailTemplatingMode      string
	TurnstileSecret, TurnstileHosts                                                            string
	TurnstileVerifyRequired                                                                    bool
	LoginCodeTTL                                                                               time.Duration
	LoginCodeAttempts                                                                          int
	DeletionTTL, ChangeEmailTTL, ChangeEmailLockout                                            time.Duration
	RegisterTTL, RegisterLockout                                                               time.Duration
	ResetTTL, ResetLockout                                                                     time.Duration
	TransferTTL, TransferLockout                                                               time.Duration
	EmailIPLimit                                                                               int
	AccessTTL, RefreshTTL, LoginLockout, InviteTTL, MailTemplatingTimeout                      time.Duration
	PasswordLogin, CodeLogin, SocialLogin, AllowRegister, AllowCreateWorkspace, MailConfigured bool
	ChangeEmail, LearnApp, Marketplace, Creators, PublicAccess, Tour, Trace                    bool
}

func loadConsole(edition string) Console {
	clients, present := os.LookupEnv("OPENAPI_KNOWN_CLIENT_IDS")
	if !present {
		clients = "difyctl"
	}
	updateURL, ok := os.LookupEnv("CHECK_UPDATE_URL")
	if !ok {
		updateURL = "https://updates.dify.ai"
	}
	days, err := strconv.ParseFloat(os.Getenv("REFRESH_TOKEN_EXPIRE_DAYS"), 64)
	if err != nil || !(days > 0) {
		days = 30
	}
	perMinute, err := strconv.Atoi(os.Getenv("OPENAPI_RATE_LIMIT_PER_TOKEN"))
	if err != nil || perMinute < 0 {
		perMinute = 500
	}
	return Console{
		DeployEnv:                 envOr("DEPLOY_ENV", "PRODUCTION"),
		LicenseExpiryNotice:       envBool("ENABLE_LICENSE_EXPIRY_NOTICE", true),
		DisableOpenAPI:            !envBool("OPENAPI_ENABLED", true),
		DisableOpenMCP:            !envBool("OPENAPI_MCP_ENABLED", true),
		DisableKnowledgeMCP:       !envBool("KNOWLEDGE_AGENT_ACCESS_ENABLED", true),
		DisableOAuthRegistration:  !envBool("OAUTH_DYNAMIC_CLIENT_REGISTRATION_ENABLED", true),
		DisableBearer:             !envBool("ENABLE_OAUTH_BEARER", true),
		KnownDeviceClients:        clients,
		DeviceStartsPerIP:         envIntOr("DEVICE_FLOW_RATE_LIMIT_PER_IP_PER_HOUR", 60),
		DeviceApprovalsPerSession: envIntOr("DEVICE_FLOW_APPROVE_RATE_LIMIT_PER_HOUR", 10),
		OAuthDeviceTTL:            oauthDays("OAUTH_TTL_DAYS", 14),
		OAuthRefreshTTL:           oauthDays("OAUTH_REFRESH_TOKEN_IDLE_DAYS", 30),
		MCPClientMetadataHosts:    os.Getenv("OAUTH_CLIENT_METADATA_ALLOWED_HOSTS"),
		MCPRegistrationPerIP:      envIntOr("OAUTH_CLIENT_REGISTRATION_RATE_LIMIT_PER_IP_PER_HOUR", 20),
		MCPRegistrationGlobal:     envIntOr("OAUTH_CLIENT_REGISTRATION_RATE_LIMIT_PER_HOUR", 400),
		OpenAPIPerMinute:          perMinute,
		OpenMCPResultLimit:        envIntOr("OPENAPI_MCP_RESULT_MAX_CHARS", 40000),
		CheckUpdateURL:            updateURL,
		ExploreBanner:             envBool("ENABLE_EXPLORE_BANNER", false), Skill: envBool("ENABLE_SKILL", true),
		KnowledgeFS:          envBool("KNOWLEDGE_FS_ENABLED", false) && (edition == "CLOUD" || edition == "ENTERPRISE" || envBool("KNOWLEDGE_FS_COMMUNITY_DEV_ENABLED", false)),
		PointAndTalk:         envBool("WORKFLOW_POINT_AND_TALK_ENABLED", true),
		EndUserAuth:          envBool("CONSOLE_END_USER_AUTH_ENABLED", false),
		WebappAccountLogin:   envBool("WEBAPP_ACCOUNT_PASSPORT_ENABLED", edition == "CLOUD"),
		AnonymousEndUserAuth: envBool("END_USER_AUTH_ALLOW_ANONYMOUS", edition == "COMMUNITY"),
		ReplaceLogo:          envBool("CAN_REPLACE_LOGO", false),
		Education:            envBool("EDUCATION_ENABLED", false),
		ConsoleOrigins:       envOr("CONSOLE_CORS_ALLOW_ORIGINS", os.Getenv("CONSOLE_WEB_URL")),
		WebOrigins:           envOr("WEB_API_CORS_ALLOW_ORIGINS", "*"),
		OpenAPIOrigins:       os.Getenv("OPENAPI_CORS_ALLOW_ORIGINS"),
		ConsoleWebURL:        os.Getenv("CONSOLE_WEB_URL"), ConsoleAPIURL: os.Getenv("CONSOLE_API_URL"),
		FilesURL:  os.Getenv("FILES_URL"),
		AppWebURL: os.Getenv("APP_WEB_URL"), ServiceAPIURL: os.Getenv("SERVICE_API_URL"), CookieDomain: strings.TrimPrefix(strings.TrimSpace(os.Getenv("COOKIE_DOMAIN")), "."),
		RedisPrefix:             strings.TrimSpace(os.Getenv("REDIS_KEY_PREFIX")),
		EmailLocales:            os.Getenv("EMAIL_ENABLED_LOCALES"),
		MailTemplatingMode:      envOr("MAIL_TEMPLATING_MODE", "sandbox"),
		MailTemplatingTimeout:   time.Duration(envIntOr("MAIL_TEMPLATING_TIMEOUT", 3)) * time.Second,
		StoragePath:             envOr("OPENDAL_FS_ROOT", envOr("STORAGE_LOCAL_PATH", "storage")),
		InitPassword:            os.Getenv("INIT_PASSWORD"),
		AdminAPIKey:             os.Getenv("ADMIN_API_KEY"),
		AccessTTL:               time.Duration(envIntOr("ACCESS_TOKEN_EXPIRE_MINUTES", 60)) * time.Minute,
		RefreshTTL:              time.Duration(days * float64(24*time.Hour)),
		EmailIPLimit:            envIntOr("EMAIL_SEND_IP_LIMIT_PER_MINUTE", 50),
		TurnstileSecret:         strings.TrimSpace(os.Getenv("TURNSTILE_SECRET_KEY")),
		TurnstileHosts:          os.Getenv("TURNSTILE_ALLOWED_HOSTNAMES"),
		TurnstileVerifyRequired: envBool("TURNSTILE_EMAIL_CODE_VERIFY_REQUIRED", false),
		LoginCodeTTL:            time.Duration(envIntOr("EMAIL_CODE_LOGIN_TOKEN_EXPIRY_MINUTES", 5)) * time.Minute,
		LoginCodeAttempts:       envIntOr("EMAIL_CODE_LOGIN_MAX_ATTEMPTS", 5),
		DeletionTTL:             time.Duration(envIntOr("ACCOUNT_DELETION_TOKEN_EXPIRY_MINUTES", 5)) * time.Minute,
		ChangeEmailTTL:          time.Duration(envIntOr("CHANGE_EMAIL_TOKEN_EXPIRY_MINUTES", 5)) * time.Minute,
		ChangeEmailLockout:      time.Duration(envIntOr("CHANGE_EMAIL_LOCKOUT_DURATION", 86400)) * time.Second,
		RegisterTTL:             time.Duration(envIntOr("EMAIL_REGISTER_TOKEN_EXPIRY_MINUTES", 5)) * time.Minute,
		RegisterLockout:         time.Duration(envIntOr("EMAIL_REGISTER_LOCKOUT_DURATION", 86400)) * time.Second,
		ResetTTL:                time.Duration(envIntOr("RESET_PASSWORD_TOKEN_EXPIRY_MINUTES", 5)) * time.Minute,
		ResetLockout:            time.Duration(envIntOr("FORGOT_PASSWORD_LOCKOUT_DURATION", 86400)) * time.Second,
		TransferTTL:             time.Duration(envIntOr("OWNER_TRANSFER_TOKEN_EXPIRY_MINUTES", 5)) * time.Minute,
		TransferLockout:         time.Duration(envIntOr("OWNER_TRANSFER_LOCKOUT_DURATION", 86400)) * time.Second,
		InviteTTL:               time.Duration(envIntOr("INVITE_EXPIRY_HOURS", 72)) * time.Hour,
		LoginLockout:            time.Duration(envIntOr("LOGIN_LOCKOUT_DURATION", 86400)) * time.Second,
		PasswordLogin:           envBool("ENABLE_EMAIL_PASSWORD_LOGIN", true), CodeLogin: envBool("ENABLE_EMAIL_CODE_LOGIN", false),
		GitHubClientID: os.Getenv("GITHUB_CLIENT_ID"), GitHubClientSecret: os.Getenv("GITHUB_CLIENT_SECRET"),
		GoogleClientID: os.Getenv("GOOGLE_CLIENT_ID"), GoogleClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"),
		SocialLogin: envBool("ENABLE_SOCIAL_OAUTH_LOGIN", false), AllowRegister: envBool("ALLOW_REGISTER", false),
		AllowCreateWorkspace: envBool("ALLOW_CREATE_WORKSPACE", false),
		MailConfigured:       os.Getenv("MAIL_TYPE") != "", ChangeEmail: envBool("ENABLE_CHANGE_EMAIL", true),
		LearnApp: envBool("ENABLE_LEARN_APP", true), Marketplace: envBool("MARKETPLACE_ENABLED", true),
		CreatorsURL:         envOr("CREATORS_PLATFORM_API_URL", "https://creators.dify.ai"),
		CreatorsOAuthClient: os.Getenv("CREATORS_PLATFORM_OAUTH_CLIENT_ID"),
		Creators:            envBool("CREATORS_PLATFORM_FEATURES_ENABLED", true), PublicAccess: envBool("WEBAPP_PUBLIC_ACCESS_ENABLED", true),
		Tour: envBool("ENABLE_STEP_BY_STEP_TOUR", false), TourStartedAt: tourStart(), Trace: envBool("OPS_AGENT_TRACE_ENABLED", false),
	}
}
func (c Console) SecureCookies() bool {
	return strings.HasPrefix(c.ConsoleWebURL, "https://") && strings.HasPrefix(c.ConsoleAPIURL, "https://")
}
func (c Console) CookieName(name string) string {
	if c.SecureCookies() && c.CookieDomain == "" {
		return "__Host-" + name
	}
	return name
}

func tourStart() *time.Time {
	value := strings.Replace(strings.TrimSpace(os.Getenv("STEP_BY_STEP_TOUR_ROLLOUT_STARTED_AT")), " ", "T", 1)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", time.DateOnly} {
		if at, err := time.Parse(layout, value); err == nil {
			return &at
		}
	}
	return nil
}
