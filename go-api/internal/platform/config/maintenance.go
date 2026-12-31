package config

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Maintenance struct {
	TiDBIdleTarget                                     int
	TiDBStatus                                         bool
	PluginUpgrades, TraceSweep                         bool
	RunLogs                                            RunLogCleanup
	History                                            HistoryCleanup
	Monitor                                            QueueMonitor
	TriggerInterval                                    time.Duration
	TriggerBatch                                       int32
	TriggerCredentialLead, TriggerSubscriptionLead     int64
	Zone                                               string
	DayStep, OAuthDays, SandboxDays, ProDays           int
	OAuth, Embeddings, UnusedDatasets, NotifyDocuments bool
	TokenUsage, ConversationInterval                   time.Duration
	ConversationBatch                                  int32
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
	if c.RunLogs, err = loadRunLogCleanup(); err != nil {
		return c, err
	}
	if c.History, err = loadHistoryCleanup(); err != nil {
		return c, err
	}
	if c.Monitor, err = loadQueueMonitor(); err != nil {
		return c, err
	}
	create, err := maintenanceEnabled("ENABLE_CREATE_TIDB_SERVERLESS_TASK", false)
	if err != nil {
		return c, err
	}
	refill, err := maintenanceEnabled("CREATE_TIDB_SERVICE_JOB_ENABLED", false)
	if err != nil {
		return c, err
	}
	if create && refill {
		c.TiDBIdleTarget = maintenanceNumber("TIDB_SERVERLESS_NUMBER", "500")
		if c.TiDBIdleTarget < 1 {
			return c, errors.New("invalid TIDB_SERVERLESS_NUMBER")
		}
	}
	if c.TiDBStatus, err = maintenanceEnabled("ENABLE_UPDATE_TIDB_SERVERLESS_STATUS_TASK", false); err != nil {
		return c, err
	}
	if c.TraceSweep, err = maintenanceEnabled("ENABLE_TRACE_PAYLOAD_SWEEP_TASK", true); err != nil {
		return c, err
	}
	if c.PluginUpgrades, err = maintenanceEnabled("ENABLE_CHECK_UPGRADABLE_PLUGIN_TASK", true); err != nil {
		return c, err
	}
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
	if c.TriggerInterval, err = maintenanceInterval("ENABLE_TRIGGER_PROVIDER_REFRESH_TASK", true, "TRIGGER_PROVIDER_REFRESH_INTERVAL", "1", time.Minute); err != nil {
		return c, err
	}
	if c.TriggerInterval > 0 {
		c.TriggerBatch = int32(maintenanceNumber("TRIGGER_PROVIDER_REFRESH_BATCH_SIZE", "200"))
		if c.TriggerBatch < 1 {
			return c, errors.New("TRIGGER_PROVIDER_REFRESH_BATCH_SIZE must be positive")
		}
		for name, out := range map[string]*int64{"TRIGGER_PROVIDER_CREDENTIAL_THRESHOLD_SECONDS": &c.TriggerCredentialLead, "TRIGGER_PROVIDER_SUBSCRIPTION_THRESHOLD_SECONDS": &c.TriggerSubscriptionLead} {
			*out, err = strconv.ParseInt(strings.TrimSpace(envOr(name, "3600")), 10, 32)
			if err != nil || *out < 0 {
				return c, errors.New("invalid " + name)
			}
		}
	}
	if c.NotifyDocuments, err = maintenanceEnabled("ENABLE_MAIL_CLEAN_DOCUMENT_NOTIFY_TASK", false); err != nil {
		return c, err
	}
	if c.UnusedDatasets, err = maintenanceEnabled("ENABLE_CLEAN_UNUSED_DATASETS_TASK", false); err != nil {
		return c, err
	}
	c.ProDays = maintenanceNumber("PLAN_PRO_CLEAN_DAY_SETTING", "7")
	if c.UnusedDatasets && c.ProDays < 1 {
		return c, errors.New("PLAN_PRO_CLEAN_DAY_SETTING must be positive")
	}
	c.DayStep = maintenanceNumber("CELERY_BEAT_SCHEDULER_TIME", "1")
	c.OAuthDays = maintenanceNumber("OAUTH_ACCESS_TOKEN_RETENTION_DAYS", "30")
	c.SandboxDays = maintenanceNumber("PLAN_SANDBOX_CLEAN_DAY_SETTING", "30")
	if c.DayStep < 1 && (c.OAuth || c.Embeddings || c.UnusedDatasets || c.History.Messages) {
		return c, errors.New("CELERY_BEAT_SCHEDULER_TIME must be positive")
	}
	if c.OAuth && c.OAuthDays <= 0 {
		return c, errors.New("OAUTH_ACCESS_TOKEN_RETENTION_DAYS must be positive")
	}
	if (c.Embeddings || c.UnusedDatasets) && c.SandboxDays <= 0 {
		return c, errors.New("PLAN_SANDBOX_CLEAN_DAY_SETTING must be positive")
	}
	return c, nil
}

type HistoryCleanup struct {
	Messages, Runs       bool
	Days, GraceDays      int
	Batch                int32
	MaxInterval, LockTTL time.Duration
}

func loadHistoryCleanup() (HistoryCleanup, error) {
	var c HistoryCleanup
	var err error
	if c.Messages, err = maintenanceEnabled("ENABLE_CLEAN_MESSAGES", false); err != nil {
		return c, err
	}
	if c.Runs, err = maintenanceEnabled("ENABLE_WORKFLOW_RUN_CLEANUP_TASK", false); err != nil {
		return c, err
	}
	if !c.Messages && !c.Runs {
		return c, nil
	}
	limits, err := LoadHistoryLimits()
	limits.Messages, limits.Runs = c.Messages, c.Runs
	return limits, err
}

// LoadHistoryLimits supplies the same limits for single-run maintenance
// commands even when both periodic cleanup jobs are disabled.
func LoadHistoryLimits() (HistoryCleanup, error) {
	var c HistoryCleanup
	const prefix = "SANDBOX_EXPIRED_RECORDS_"
	grace, err := strconv.ParseInt(strings.TrimSpace(envOr(prefix+"CLEAN_GRACEFUL_PERIOD", "21")), 10, 32)
	if err != nil || grace < 0 {
		return c, errors.New(prefix + "CLEAN_GRACEFUL_PERIOD must be nonnegative")
	}
	c.GraceDays = int(grace)
	c.Days = maintenanceNumber(prefix+"RETENTION_DAYS", "30")
	c.Batch = int32(maintenanceNumber(prefix+"CLEAN_BATCH_SIZE", "1000"))
	c.MaxInterval = time.Duration(maintenanceNumber(prefix+"CLEAN_BATCH_MAX_INTERVAL", "200")) * time.Millisecond
	c.LockTTL = time.Duration(maintenanceNumber(prefix+"CLEAN_TASK_LOCK_TTL", "90000")) * time.Second
	if c.Days < 1 || c.Batch < 1 || c.MaxInterval <= 0 || c.LockTTL <= 0 {
		return c, errors.New("history retention days, batch size, interval and lock TTL must be positive")
	}
	return c, nil
}

// The precise workflow filter is independent of Sandbox subscription cleanup.
type RunLogCleanup struct {
	Enabled   bool
	Days      int
	Batch     int32
	Workflows []string
}

func loadRunLogCleanup() (RunLogCleanup, error) {
	var c RunLogCleanup
	var err error
	if c.Enabled, err = maintenanceEnabled("WORKFLOW_LOG_CLEANUP_ENABLED", false); err != nil || !c.Enabled {
		return c, err
	}
	c.Days = maintenanceNumber("WORKFLOW_LOG_RETENTION_DAYS", "30")
	c.Batch = int32(maintenanceNumber("WORKFLOW_LOG_CLEANUP_BATCH_SIZE", "100"))
	if c.Days < 1 || c.Batch < 1 {
		return c, errors.New("workflow log retention days and batch size must be positive")
	}
	list := strings.TrimSpace(envOr("WORKFLOW_LOG_CLEANUP_SPECIFIC_WORKFLOW_IDS", ""))
	if list == "" {
		return c, nil
	}
	for _, token := range strings.Split(list, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		id, err := uuid.Parse(token)
		if err != nil {
			return c, errors.New("invalid WORKFLOW_LOG_CLEANUP_SPECIFIC_WORKFLOW_IDS")
		}
		c.Workflows = append(c.Workflows, id.String())
	}
	if len(c.Workflows) == 0 {
		return c, errors.New("empty WORKFLOW_LOG_CLEANUP_SPECIFIC_WORKFLOW_IDS list")
	}
	return c, nil
}
