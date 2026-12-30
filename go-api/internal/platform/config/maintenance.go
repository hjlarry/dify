package config

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

type Maintenance struct {
	Zone                             string
	DayStep, OAuthDays, SandboxDays  int
	OAuth, Embeddings                bool
	TokenUsage, ConversationInterval time.Duration
	ConversationBatch                int32
}

func maintenanceEnabled(name string, defaultValue bool) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(envOr(name, strconv.FormatBool(defaultValue)))) {
	case "true", "1", "yes", "on", "t", "y":
		return true, nil
	case "false", "0", "no", "off", "f", "n":
		return false, nil
	}
	return false, errors.New("invalid boolean for " + name)
}

func maintenanceNumber(name, def string) int {
	n, err := strconv.ParseInt(strings.TrimSpace(envOr(name, def)), 10, 32)
	if err != nil {
		return 0
	}
	return int(n)
}

func maintenanceInterval(flag string, enabled bool, key, fallback string, unit time.Duration) (time.Duration, error) {
	on, err := maintenanceEnabled(flag, enabled)
	if err != nil || !on {
		return 0, err
	}
	n := maintenanceNumber(key, fallback)
	if n < 1 || int64(n) > math.MaxInt64/int64(2*unit) {
		return 0, errors.New("invalid " + key)
	}
	return time.Duration(n) * unit, nil
}

func LoadMaintenance() (Maintenance, error) {
	c := Maintenance{Zone: envOr("LOG_TZ", "UTC")}
	var err error
	if c.OAuth, err = maintenanceEnabled("ENABLE_CLEAN_OAUTH_ACCESS_TOKENS_TASK", true); err != nil {
		return c, err
	}
	if c.Embeddings, err = maintenanceEnabled("ENABLE_CLEAN_EMBEDDING_CACHE_TASK", false); err != nil {
		return c, err
	}
	if c.TokenUsage, err = maintenanceInterval("ENABLE_API_TOKEN_LAST_USED_UPDATE_TASK", true, "API_TOKEN_LAST_USED_UPDATE_INTERVAL", "30", time.Minute); err != nil {
		return c, err
	}
	if c.ConversationInterval, err = maintenanceInterval("ENABLE_CONVERSATION_CLEANUP_TASK", true, "CONVERSATION_CLEANUP_TASK_INTERVAL", "5", time.Minute); err != nil {
		return c, err
	}
	c.ConversationBatch = int32(maintenanceNumber("CONVERSATION_CLEANUP_BATCH_SIZE", "100"))
	if c.ConversationInterval > 0 && c.ConversationBatch < 1 {
		return c, errors.New("CONVERSATION_CLEANUP_BATCH_SIZE must be positive")
	}
	c.DayStep = maintenanceNumber("CELERY_BEAT_SCHEDULER_TIME", "1")
	c.OAuthDays = maintenanceNumber("OAUTH_ACCESS_TOKEN_RETENTION_DAYS", "30")
	c.SandboxDays = maintenanceNumber("PLAN_SANDBOX_CLEAN_DAY_SETTING", "30")
	if c.DayStep < 1 && (c.OAuth || c.Embeddings) {
		return c, errors.New("CELERY_BEAT_SCHEDULER_TIME must be positive")
	}
	if c.OAuth && c.OAuthDays <= 0 {
		return c, errors.New("OAUTH_ACCESS_TOKEN_RETENTION_DAYS must be positive")
	}
	if c.Embeddings && c.SandboxDays <= 0 {
		return c, errors.New("PLAN_SANDBOX_CLEAN_DAY_SETTING must be positive")
	}
	return c, nil
}
