package config

import (
	"testing"
	"time"
)

func TestTraceCollectionLimits(t *testing.T) {
	for _, key := range []string{"ENABLED", "MAX_SPANS", "MAX_BYTES", "BATCH_MAX_BYTES", "COLLECTION_TIMEOUT", "EXPORT_LEASE_SECONDS", "MAX_ATTEMPTS", "RETENTION_DAYS"} {
		t.Setenv("OPS_AGENT_TRACE_"+key, "")
	}
	t.Setenv("ENABLE_APPLICATION_TRACE_RECONCILE_TASK", "")
	c := LoadFromEnv()
	if c.Console.Trace || c.Tracing != (Tracing{4096, 16777216, 2097152, 3 * time.Minute, 2 * time.Minute, 8, 7, true}) {
		t.Fatal(c.Tracing)
	}
	t.Setenv("OPS_AGENT_TRACE_ENABLED", "true")
	t.Setenv("OPS_AGENT_TRACE_MAX_SPANS", "16")
	t.Setenv("OPS_AGENT_TRACE_MAX_BYTES", "3000")
	t.Setenv("OPS_AGENT_TRACE_BATCH_MAX_BYTES", "2000")
	t.Setenv("OPS_AGENT_TRACE_COLLECTION_TIMEOUT", "200")
	t.Setenv("OPS_AGENT_TRACE_EXPORT_LEASE_SECONDS", "90")
	t.Setenv("OPS_AGENT_TRACE_MAX_ATTEMPTS", "3")
	t.Setenv("OPS_AGENT_TRACE_RETENTION_DAYS", "5")
	t.Setenv("ENABLE_APPLICATION_TRACE_RECONCILE_TASK", "false")
	c = LoadFromEnv()
	if !c.Console.Trace || c.Tracing != (Tracing{16, 3000, 2000, 200 * time.Second, 90 * time.Second, 3, 5, false}) {
		t.Fatal(c.Tracing)
	}
}

func TestDeploymentEdition(t *testing.T) {
	for _, tc := range []struct {
		input, edition            string
		billing, enterprise, rbac bool
	}{
		{"", "COMMUNITY", false, false, false},
		{"CLOUD", "CLOUD", true, false, true},
		{"ENTERPRISE", "ENTERPRISE", false, true, false},
	} {
		t.Run(tc.edition, func(t *testing.T) {
			t.Setenv("DEPLOYMENT_EDITION", tc.input)
			t.Setenv("RBAC_ENABLED", "false")
			if tc.rbac {
				t.Setenv("RBAC_ENABLED", "true")
			}
			t.Setenv("BILLING_API_URL", "https://billing.example/v1")
			t.Setenv("BILLING_QUOTA_API_URL", "")
			t.Setenv("ENTERPRISE_API_URL", "https://enterprise.example")
			t.Setenv("ENTERPRISE_RBAC_API_URL", "")
			cfg := LoadFromEnv()
			if cfg.Edition != tc.edition || cfg.BillingEnabled != tc.billing ||
				cfg.EnterpriseEnabled != tc.enterprise || cfg.RBACEnabled != tc.rbac {
				t.Fatalf("unexpected edition policy for %q", tc.input)
			}
			if cfg.BillingQuotaAPIURL != "https://billing.example/v1" || cfg.EnterpriseRBACAPIURL != "https://enterprise.example" {
				t.Fatal("quota and RBAC clients must fall back to their service URLs")
			}
		})
	}
}

func TestAgentShellEnabled(t *testing.T) {
	for raw, want := range map[string]bool{"": true, "true": true, "false": false, "0": false} {
		t.Setenv("AGENT_SHELL_ENABLED", raw)
		if LoadFromEnv().AgentShellEnabled != want {
			t.Errorf("AGENT_SHELL_ENABLED=%q", raw)
		}
	}
}

func TestWebPassportDefaults(t *testing.T) {
	for _, edition := range []string{"COMMUNITY", "ENTERPRISE", "CLOUD"} {
		t.Setenv("WEBAPP_ACCOUNT_PASSPORT_ENABLED", "")
		t.Setenv("END_USER_AUTH_ALLOW_ANONYMOUS", "")
		c := loadConsole(edition)
		if c.WebappAccountLogin != (edition == "CLOUD") || c.AnonymousEndUserAuth != (edition == "COMMUNITY") {
			t.Fatal(edition)
		}
		t.Setenv("WEBAPP_ACCOUNT_PASSPORT_ENABLED", "true")
		t.Setenv("END_USER_AUTH_ALLOW_ANONYMOUS", "false")
		c = loadConsole(edition)
		if !c.WebappAccountLogin || c.AnonymousEndUserAuth {
			t.Fatal(edition)
		}
	}
}

// spec: knowledge-agent-access/token-lifetimes
func TestOAuthRefreshTTL(t *testing.T) {
	for raw, days := range map[string]int{"": 30, "abc": 30, "-1": 1, "0": 1, "2": 2, "365": 365, "999": 365} {
		t.Setenv("OAUTH_REFRESH_TOKEN_IDLE_DAYS", raw)
		if got := LoadFromEnv().OAuthRefreshTTL; got != time.Duration(days)*24*time.Hour {
			t.Error(raw, got)
		}
	}
}

func TestMCPRegistrationSettings(t *testing.T) {
	const ip = "OAUTH_CLIENT_REGISTRATION_RATE_LIMIT_PER_IP_PER_HOUR"
	const global = "OAUTH_CLIENT_REGISTRATION_RATE_LIMIT_PER_HOUR"
	t.Setenv(ip, "")
	t.Setenv(global, "")
	if cfg := LoadFromEnv(); cfg.MCPRegistrationPerIP != 20 || cfg.MCPRegistrationGlobal != 400 {
		t.Fatal("client rate defaults")
	}
	t.Setenv(ip, "3")
	t.Setenv(global, "9")
	t.Setenv("OAUTH_CLIENT_METADATA_ALLOWED_HOSTS", "client.example.org")
	if cfg := LoadFromEnv(); cfg.MCPRegistrationPerIP != 3 || cfg.MCPRegistrationGlobal != 9 || cfg.MCPClientMetadataHosts != "client.example.org" {
		t.Fatal("client rate overrides")
	}
}

// spec: knowledge-agent-access/default-limit-and-switching-it-off
func TestOpenAPIOptions(t *testing.T) {
	for _, k := range []string{"OPENAPI_MCP_RESULT_MAX_CHARS", "OPENAPI_ENABLED", "OPENAPI_MCP_ENABLED", "OAUTH_DYNAMIC_CLIENT_REGISTRATION_ENABLED", "KNOWLEDGE_AGENT_ACCESS_ENABLED", "ENABLE_OAUTH_BEARER", "OPENAPI_RATE_LIMIT_PER_TOKEN"} {
		t.Setenv(k, "")
	}
	if cfg := LoadFromEnv(); cfg.DisableOpenAPI || cfg.DisableOpenMCP || cfg.DisableKnowledgeMCP || cfg.DisableOAuthRegistration || cfg.DisableBearer || cfg.OpenAPIPerMinute != 500 || cfg.OpenMCPResultLimit != 40000 {
		t.Fatal("default OpenAPI configuration")
	}
	t.Setenv("OPENAPI_ENABLED", "false")
	t.Setenv("OPENAPI_RATE_LIMIT_PER_TOKEN", "0")
	if cfg := LoadFromEnv(); !cfg.DisableOpenAPI || cfg.DisableBearer || cfg.OpenAPIPerMinute != 0 {
		t.Fatal("turning off OpenAPI must preserve the shared login feature")
	}
	t.Setenv("OAUTH_DYNAMIC_CLIENT_REGISTRATION_ENABLED", "false")
	t.Setenv("KNOWLEDGE_AGENT_ACCESS_ENABLED", "false")
	t.Setenv("OPENAPI_MCP_ENABLED", "false")
	t.Setenv("ENABLE_OAUTH_BEARER", "false")
	t.Setenv("OPENAPI_RATE_LIMIT_PER_TOKEN", "42")
	t.Setenv("OPENAPI_MCP_RESULT_MAX_CHARS", "2100")
	if cfg := LoadFromEnv(); !cfg.DisableBearer || !cfg.DisableOpenMCP || !cfg.DisableKnowledgeMCP || !cfg.DisableOAuthRegistration || cfg.OpenAPIPerMinute != 42 || cfg.OpenMCPResultLimit != 2100 {
		t.Fatal("explicit bearer settings")
	}
}

func TestRBACResourceDefaults(t *testing.T) {
	const app = "RBAC_APP_AUTO_INCLUDE_WORKSPACE_MEMBERS"
	const dataset = "RBAC_DATASET_AUTO_INCLUDE_WORKSPACE_MEMBERS"
	t.Setenv(app, "")
	t.Setenv(dataset, "")
	if c := LoadFromEnv(); !c.RBACAppAutoInclude || c.RBACDatasetAutoInclude {
		t.Fatal("unexpected auto-inclusion defaults")
	}
	t.Setenv(app, "false")
	t.Setenv(dataset, "true")
	if c := LoadFromEnv(); c.RBACAppAutoInclude || !c.RBACDatasetAutoInclude {
		t.Fatal("environment ignored")
	}
}

func TestMeteringInterval(t *testing.T) {
	for raw, seconds := range map[string]float64{"": 60, "1": 1, "0": 0, "-1": 0, "invalid": 0, "1.5": 0, " 45 ": 45, "999999999999999999999": 0} {
		t.Setenv("AGENT_SANDBOX_METERING_INTERVAL_SECONDS", raw)
		if got := LoadFromEnv().MeteringInterval.Seconds(); got != seconds {
			t.Fatal(raw, got)
		}
	}
}

func TestAccountDeletionTTL(t *testing.T) {
	for minutes, want := range map[string]time.Duration{"": 5 * time.Minute, "12": 12 * time.Minute} {
		t.Setenv("ACCOUNT_DELETION_TOKEN_EXPIRY_MINUTES", minutes)
		if got := LoadFromEnv().DeletionTTL; got != want {
			t.Fatal(minutes, got)
		}
	}
}

func TestAgentPackageLimits(t *testing.T) {
	for _, key := range []string{"AGENT_PACKAGE_MAX_BYTES", "AGENT_PACKAGE_MAX_MANIFEST_BYTES", "AGENT_PACKAGE_MAX_ENTRIES", "APP_PACKAGE_MAX_WORKFLOW_TOOLS"} {
		t.Setenv(key, "")
	}
	c := LoadFromEnv()
	if c.AgentPackageBytes != 512<<20 || c.AgentManifestBytes != 5<<20 || c.AgentPackageEntries != 5000 || c.AgentPackageTools != 20 {
		t.Fatal("Agent package defaults")
	}
	t.Setenv("AGENT_PACKAGE_MAX_BYTES", "7000000")
	t.Setenv("AGENT_PACKAGE_MAX_MANIFEST_BYTES", "1024")
	t.Setenv("APP_PACKAGE_MAX_WORKFLOW_TOOLS", "3")
	t.Setenv("AGENT_PACKAGE_MAX_ENTRIES", "30")
	c = LoadFromEnv()
	if c.AgentPackageBytes != 7000000 || c.AgentManifestBytes != 1024 || c.AgentPackageEntries != 30 || c.AgentPackageTools != 3 {
		t.Fatal("Agent package overrides")
	}
}

func TestCreatorsSettings(t *testing.T) {
	t.Setenv("CREATORS_PLATFORM_API_URL", "")
	t.Setenv("CREATORS_PLATFORM_OAUTH_CLIENT_ID", "")
	t.Setenv("CREATORS_PLATFORM_FEATURES_ENABLED", "")
	c := LoadFromEnv()
	if !c.Creators || c.CreatorsURL != "https://creators.dify.ai" || c.CreatorsOAuthClient != "" {
		t.Fatal("creators defaults")
	}
	t.Setenv("CREATORS_PLATFORM_API_URL", "https://creators.example/tenant")
	t.Setenv("CREATORS_PLATFORM_OAUTH_CLIENT_ID", "client")
	t.Setenv("CREATORS_PLATFORM_FEATURES_ENABLED", "false")
	c = LoadFromEnv()
	if c.Creators || c.CreatorsURL != "https://creators.example/tenant" || c.CreatorsOAuthClient != "client" {
		t.Fatal("creators overrides")
	}
}

func TestDeviceTokenSettings(t *testing.T) {
	t.Setenv("OPENAPI_KNOWN_CLIENT_IDS", "")
	for raw, want := range map[string]int{"": 14, "n/a": 14, "-10": 1, "0": 1, " 58 ": 58, "366": 365} {
		t.Setenv("OAUTH_TTL_DAYS", raw)
		cfg := LoadFromEnv()
		if cfg.KnownDeviceClients != "" || cfg.OAuthDeviceTTL != time.Duration(want)*24*time.Hour {
			t.Fatal(raw, cfg.OAuthDeviceTTL)
		}
	}
	t.Setenv("OPENAPI_KNOWN_CLIENT_IDS", "difyctl,client2")
	if got := LoadFromEnv().KnownDeviceClients; got != "difyctl,client2" {
		t.Fatal(got)
	}
}

func TestAdministrativeInnerAPI(t *testing.T) {
	t.Setenv("INNER_API_KEY_FOR_PLUGIN", "plugin")
	t.Setenv("INNER_API_KEY", "")
	t.Setenv("INNER_API", "")
	if cfg := LoadFromEnv(); cfg.InnerAPI || cfg.InnerAPIKey != "" || cfg.PluginInnerKey != "plugin" {
		t.Fatal("unexpected inner API defaults")
	}
	t.Setenv("INNER_API_KEY", "admin")
	t.Setenv("INNER_API", "true")
	if cfg := LoadFromEnv(); !cfg.InnerAPI || cfg.InnerAPIKey != "admin" || cfg.PluginInnerKey != "plugin" {
		t.Fatal("wrong inner API configuration")
	}
}

func TestWorkspacePluginSettings(t *testing.T) {
	t.Setenv("NEW_USER_DEFAULT_PLUGIN_IDS", " , ")
	if ids := LoadFromEnv().DefaultPluginIDs; len(ids) != 0 {
		t.Fatal(ids)
	}
	t.Setenv("NEW_USER_DEFAULT_PLUGIN_IDS", " acme/one,  , acme/two ,acme/one ")
	t.Setenv("NEW_USER_DEFAULT_MODELS", "llm:acme/one/text:model:latest")
	c := LoadFromEnv()
	if len(c.DefaultPluginIDs) != 2 || c.DefaultPluginIDs[0] != "acme/one" || c.DefaultPluginIDs[1] != "acme/two" || c.DefaultModels != "llm:acme/one/text:model:latest" {
		t.Fatal(c.DefaultPluginIDs)
	}
}

func TestEnterpriseCredentialPolicyMode(t *testing.T) {
	const k = "ENTERPRISE_DISABLE_RUNTIME_CREDENTIAL_CHECK"
	t.Setenv("DEPLOYMENT_EDITION", "ENTERPRISE")
	for _, s := range []string{"", "false", "malformed", "true"} {
		t.Setenv(k, s)
		if LoadFromEnv().DisableRuntimeCredentialCheck != (s == "true") {
			t.Fatal(s)
		}
	}
	t.Setenv("DEPLOYMENT_EDITION", "COMMUNITY")
	if LoadFromEnv().DisableRuntimeCredentialCheck {
		t.Fatal("enterprise setting leaked to community")
	}
}
