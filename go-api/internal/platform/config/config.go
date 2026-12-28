package config

import (
	"os"
	"strconv"
	"time"
)

// Config holds runtime configuration for go-api and go-worker.
// Environment variable names stay 100% compatible with Dify 1.0 deployments.
type Config struct {
	HTTPAddr           string
	DatabaseURL        string
	RedisURL           string
	SecretKey          string
	PasswordPepper     string
	PluginDaemonURL    string
	PluginDaemonKey    string
	SandboxURL         string
	SandboxAPIKey      string
	SaaSGRPCAddr       string
	EnterpriseGRPCAddr string
	Edition            string // "SELF_HOSTED" | "CLOUD" | "ENTERPRISE"
	ShutdownTimeout    time.Duration
}

// LoadFromEnv loads configuration from process environment variables with safe local defaults.
func LoadFromEnv() Config {
	return Config{
		HTTPAddr:           envOr("GO_API_ADDR", ":5001"),
		DatabaseURL:        envOr("DATABASE_URL", ""),
		RedisURL:           envOr("REDIS_URL", ""),
		SecretKey:          envOr("SECRET_KEY", ""),
		PasswordPepper:     envOr("PASSWORD_PEPPER", ""),
		PluginDaemonURL:    envOr("PLUGIN_DAEMON_URL", "http://127.0.0.1:5002"),
		PluginDaemonKey:    envOr("PLUGIN_DAEMON_KEY", ""),
		SandboxURL:         envOr("CODE_EXECUTION_ENDPOINT", "http://127.0.0.1:8194"),
		SandboxAPIKey:      envOr("CODE_EXECUTION_API_KEY", ""),
		SaaSGRPCAddr:       envOr("SAAS_GRPC_ADDR", ""),
		EnterpriseGRPCAddr: envOr("ENTERPRISE_GRPC_ADDR", ""),
		Edition:            envOr("EDITION", "SELF_HOSTED"),
		ShutdownTimeout:    time.Duration(envIntOr("SHUTDOWN_TIMEOUT_SECONDS", 15)) * time.Second,
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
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
