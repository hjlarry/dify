package config

import (
	"errors"
	"strconv"
	"strings"
)

type Maintenance struct {
	Zone                            string
	DayStep, OAuthDays, SandboxDays int
	OAuth, Embeddings               bool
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

func LoadMaintenance() (Maintenance, error) {
	c := Maintenance{Zone: envOr("LOG_TZ", "UTC")}
	var err error
	if c.OAuth, err = maintenanceEnabled("ENABLE_CLEAN_OAUTH_ACCESS_TOKENS_TASK", true); err != nil {
		return c, err
	}
	if c.Embeddings, err = maintenanceEnabled("ENABLE_CLEAN_EMBEDDING_CACHE_TASK", false); err != nil {
		return c, err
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
