package config

import (
	"os"
	"strconv"
	"time"
)

// Config holds runtime configuration for go-api and go-worker.
type Config struct {
	HTTPAddr             string
	DatabaseURL          string
	RedisURL             string
	SecretKey            string
	PasswordPepper       string
	PluginDaemonURL      string
	PluginDaemonKey      string
	SandboxURL           string
	SandboxAPIKey        string
	BillingEnabled       bool
	BillingAPIURL        string
	BillingQuotaAPIURL   string
	BillingAPISecretKey  string
	EnterpriseEnabled    bool
	RBACEnabled          bool
	EnterpriseAPIURL     string
	EnterpriseRBACAPIURL string
	EnterpriseAPISecret  string
	SaaSGRPCAddr         string // Phase 2 optional unified gRPC transport
	EnterpriseGRPCAddr   string // Phase 2 optional unified gRPC transport
	Edition              string // "COMMUNITY" | "CLOUD" | "ENTERPRISE"
	ShutdownTimeout      time.Duration
}

// LoadFromEnv loads configuration from process environment variables with safe local defaults.
func LoadFromEnv() Config {
	edition := envOr("DEPLOYMENT_EDITION", "COMMUNITY")
	billingURL := envOr("BILLING_API_URL", "")
	enterpriseURL := envOr("ENTERPRISE_API_URL", "")
	return Config{
		HTTPAddr:             envOr("GO_API_ADDR", ":5001"),
		DatabaseURL:          envOr("DATABASE_URL", ""),
		RedisURL:             envOr("REDIS_URL", ""),
		SecretKey:            envOr("SECRET_KEY", ""),
		PasswordPepper:       envOr("PASSWORD_PEPPER", ""),
		PluginDaemonURL:      envOr("PLUGIN_DAEMON_URL", "http://127.0.0.1:5002"),
		PluginDaemonKey:      envOr("PLUGIN_DAEMON_KEY", ""),
		SandboxURL:           envOr("CODE_EXECUTION_ENDPOINT", "http://127.0.0.1:8194"),
		SandboxAPIKey:        envOr("CODE_EXECUTION_API_KEY", ""),
		BillingEnabled:       edition == "CLOUD",
		BillingAPIURL:        billingURL,
		BillingQuotaAPIURL:   envOr("BILLING_QUOTA_API_URL", billingURL),
		BillingAPISecretKey:  envOr("BILLING_API_SECRET_KEY", ""),
		EnterpriseEnabled:    edition == "ENTERPRISE",
		RBACEnabled:          envBool("RBAC_ENABLED", false),
		EnterpriseAPIURL:     enterpriseURL,
		EnterpriseRBACAPIURL: envOr("ENTERPRISE_RBAC_API_URL", enterpriseURL),
		EnterpriseAPISecret:  envOr("ENTERPRISE_API_SECRET_KEY", ""),
		SaaSGRPCAddr:         envOr("SAAS_GRPC_ADDR", ""),
		EnterpriseGRPCAddr:   envOr("ENTERPRISE_GRPC_ADDR", ""),
		Edition:              edition,
		ShutdownTimeout:      time.Duration(envIntOr("SHUTDOWN_TIMEOUT_SECONDS", 15)) * time.Second,
	}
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

func envIntOr(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}
