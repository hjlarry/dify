package config

import (
	"testing"
	"time"
)

func TestMaintenanceSettings(t *testing.T) {
	keys := []string{"LOG_TZ", "ENABLE_TRACE_PAYLOAD_SWEEP_TASK", "ENABLE_CHECK_UPGRADABLE_PLUGIN_TASK", "CELERY_BEAT_SCHEDULER_TIME", "ENABLE_CLEAN_OAUTH_ACCESS_TOKENS_TASK", "OAUTH_ACCESS_TOKEN_RETENTION_DAYS", "ENABLE_CLEAN_EMBEDDING_CACHE_TASK", "PLAN_SANDBOX_CLEAN_DAY_SETTING", "ENABLE_API_TOKEN_LAST_USED_UPDATE_TASK", "API_TOKEN_LAST_USED_UPDATE_INTERVAL", "ENABLE_CONVERSATION_CLEANUP_TASK", "CONVERSATION_CLEANUP_TASK_INTERVAL", "CONVERSATION_CLEANUP_BATCH_SIZE", "ENABLE_TRIGGER_PROVIDER_REFRESH_TASK", "TRIGGER_PROVIDER_REFRESH_INTERVAL", "TRIGGER_PROVIDER_REFRESH_BATCH_SIZE", "TRIGGER_PROVIDER_CREDENTIAL_THRESHOLD_SECONDS", "TRIGGER_PROVIDER_SUBSCRIPTION_THRESHOLD_SECONDS"}
	for _, key := range keys {
		t.Setenv(key, "")
	}
	m, err := LoadMaintenance()
	if err != nil || !m.TraceSweep || !m.PluginUpgrades || m.TriggerInterval != time.Minute || m.TriggerBatch != 200 || m.TriggerCredentialLead != 3600 || m.TriggerSubscriptionLead != 3600 || m.ConversationInterval != 5*time.Minute || m.ConversationBatch != 100 || m.TokenUsage != 30*time.Minute || !m.OAuth || m.Embeddings || m.OAuthDays != 30 || m.SandboxDays != 30 || m.DayStep != 1 || m.Zone != "UTC" {
		t.Fatal(m, err)
	}
	t.Setenv("TRIGGER_PROVIDER_CREDENTIAL_THRESHOLD_SECONDS", "0")
	t.Setenv("TRIGGER_PROVIDER_SUBSCRIPTION_THRESHOLD_SECONDS", "15")
	t.Setenv("TRIGGER_PROVIDER_REFRESH_BATCH_SIZE", "10")
	t.Setenv("TRIGGER_PROVIDER_REFRESH_INTERVAL", "3")
	t.Setenv("CONVERSATION_CLEANUP_TASK_INTERVAL", "9")
	t.Setenv("CONVERSATION_CLEANUP_BATCH_SIZE", "32")
	t.Setenv("API_TOKEN_LAST_USED_UPDATE_INTERVAL", "7")
	t.Setenv("LOG_TZ", "Asia/Shanghai")
	t.Setenv("CELERY_BEAT_SCHEDULER_TIME", "3")
	t.Setenv("ENABLE_CLEAN_EMBEDDING_CACHE_TASK", "yes")
	t.Setenv("ENABLE_TRACE_PAYLOAD_SWEEP_TASK", "no")
	t.Setenv("ENABLE_CHECK_UPGRADABLE_PLUGIN_TASK", "off")
	t.Setenv("PLAN_SANDBOX_CLEAN_DAY_SETTING", "60")
	t.Setenv("OAUTH_ACCESS_TOKEN_RETENTION_DAYS", "45")
	m, err = LoadMaintenance()
	if err != nil || m.TraceSweep || m.PluginUpgrades || m.TriggerInterval != 3*time.Minute || m.TriggerBatch != 10 || m.TriggerCredentialLead != 0 || m.TriggerSubscriptionLead != 15 || m.ConversationInterval != 9*time.Minute || m.ConversationBatch != 32 || m.TokenUsage != 7*time.Minute || !m.Embeddings || m.OAuthDays != 45 || m.SandboxDays != 60 || m.DayStep != 3 || m.Zone != "Asia/Shanghai" {
		t.Fatal(m, err)
	}
	for _, k := range keys[1:] {
		t.Run(k, func(t *testing.T) {
			for _, bad := range []string{"invalid", "-1", "18446744073709551615"} {
				t.Setenv(k, bad)
				if _, err := LoadMaintenance(); err == nil {
					t.Fatal("accepted", k, bad)
				}
			}
		})
	}
	t.Setenv("API_TOKEN_LAST_USED_UPDATE_INTERVAL", "2147483647")
	if _, err := LoadMaintenance(); err == nil {
		t.Fatal("interval overflows the slot TTL")
	}
	t.Setenv("ENABLE_TRIGGER_PROVIDER_REFRESH_TASK", "off")
	t.Setenv("ENABLE_CONVERSATION_CLEANUP_TASK", "off")
	t.Setenv("ENABLE_API_TOKEN_LAST_USED_UPDATE_TASK", "false")
	t.Setenv("ENABLE_CLEAN_OAUTH_ACCESS_TOKENS_TASK", "off")
	t.Setenv("OAUTH_ACCESS_TOKEN_RETENTION_DAYS", "0")
	if m, err = LoadMaintenance(); err != nil || m.OAuth || m.TokenUsage != 0 || m.ConversationInterval != 0 || m.TriggerInterval != 0 {
		t.Fatal(m, err)
	}
}

func TestInactiveDatasetSettings(t *testing.T) {
	t.Setenv("ENABLE_MAIL_CLEAN_DOCUMENT_NOTIFY_TASK", "")
	t.Setenv("ENABLE_CLEAN_UNUSED_DATASETS_TASK", "")
	t.Setenv("PLAN_PRO_CLEAN_DAY_SETTING", "")
	t.Setenv("PLAN_SANDBOX_CLEAN_DAY_SETTING", "")
	if c, err := LoadMaintenance(); err != nil || c.UnusedDatasets || c.NotifyDocuments || c.ProDays != 7 || c.SandboxDays != 30 {
		t.Fatal(c, err)
	}
	t.Setenv("ENABLE_MAIL_CLEAN_DOCUMENT_NOTIFY_TASK", "true")
	t.Setenv("ENABLE_CLEAN_UNUSED_DATASETS_TASK", "on")
	t.Setenv("PLAN_PRO_CLEAN_DAY_SETTING", "10")
	if c, err := LoadMaintenance(); err != nil || !c.UnusedDatasets || !c.NotifyDocuments || c.ProDays != 10 {
		t.Fatal(c, err)
	}
	for _, k := range []string{"PLAN_PRO_CLEAN_DAY_SETTING", "PLAN_SANDBOX_CLEAN_DAY_SETTING", "CELERY_BEAT_SCHEDULER_TIME"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, "0")
			if _, err := LoadMaintenance(); err == nil {
				t.Fatal("zero threshold", k)
			}
		})
	}
}

func TestHistorySettings(t *testing.T) {
	const prefix = "SANDBOX_EXPIRED_RECORDS_"
	for _, name := range []string{"CLEAN_GRACEFUL_PERIOD", "RETENTION_DAYS", "CLEAN_BATCH_SIZE", "CLEAN_BATCH_MAX_INTERVAL", "CLEAN_TASK_LOCK_TTL"} {
		t.Setenv(prefix+name, "")
	}
	t.Setenv("ENABLE_CLEAN_MESSAGES", "")
	t.Setenv("ENABLE_WORKFLOW_RUN_CLEANUP_TASK", "")
	if c, err := LoadMaintenance(); err != nil || c.History.Messages || c.History.Runs {
		t.Fatal(c, err)
	}
	t.Setenv("ENABLE_WORKFLOW_RUN_CLEANUP_TASK", "true")
	if c, err := LoadMaintenance(); err != nil || !c.History.Runs || c.History.Messages || c.History.GraceDays != 21 || c.History.Days != 30 {
		t.Fatal(c, err)
	}
	t.Setenv("ENABLE_WORKFLOW_RUN_CLEANUP_TASK", "false")
	t.Setenv("ENABLE_CLEAN_MESSAGES", "true")
	c, err := LoadMaintenance()
	if err != nil || c.History != (HistoryCleanup{Messages: true, Days: 30, GraceDays: 21, Batch: 1000, MaxInterval: 200 * time.Millisecond, LockTTL: 25 * time.Hour}) {
		t.Fatal(c, err)
	}
	for _, name := range []string{"CLEAN_GRACEFUL_PERIOD", "RETENTION_DAYS", "CLEAN_BATCH_SIZE", "CLEAN_BATCH_MAX_INTERVAL", "CLEAN_TASK_LOCK_TTL"} {
		t.Run(name, func(t *testing.T) {
			for _, v := range []string{"-1", "invalid", "2147483648", "0"} {
				t.Setenv(prefix+name, v)
				_, err := LoadMaintenance()
				if (err == nil) != (v == "0" && name == "CLEAN_GRACEFUL_PERIOD") {
					t.Fatal(name, v, err)
				}
			}
		})
	}
	t.Setenv("ENABLE_CLEAN_OAUTH_ACCESS_TOKENS_TASK", "false")
	t.Setenv("CELERY_BEAT_SCHEDULER_TIME", "0")
	if _, err := LoadMaintenance(); err == nil {
		t.Fatal("zero step")
	}
}

func TestPreciseSettings(t *testing.T) {
	const ids = "WORKFLOW_LOG_CLEANUP_SPECIFIC_WORKFLOW_IDS"
	const one = "11111111-1111-4111-8111-111111111111"
	const two = "22222222-2222-4222-8222-222222222222"
	t.Setenv("WORKFLOW_LOG_CLEANUP_ENABLED", "")
	t.Setenv(ids, "")
	t.Setenv("WORKFLOW_LOG_CLEANUP_BATCH_SIZE", "")
	t.Setenv("WORKFLOW_LOG_RETENTION_DAYS", "")
	if c, err := LoadMaintenance(); err != nil || c.RunLogs.Enabled {
		t.Fatal(c, err)
	}
	t.Setenv("WORKFLOW_LOG_CLEANUP_ENABLED", "true")
	if c, err := LoadMaintenance(); err != nil || !c.RunLogs.Enabled || c.RunLogs.Batch != 100 || c.RunLogs.Days != 30 || len(c.RunLogs.Workflows) != 0 {
		t.Fatal(c, err)
	}
	for _, v := range []string{" , ,", one + ",mistyped", "not-an-id"} {
		t.Setenv(ids, v)
		if _, err := LoadMaintenance(); err == nil {
			t.Fatal("invalid list accepted", v)
		}
	}
	t.Setenv(ids, " "+one+", , "+two+", ")
	t.Setenv("WORKFLOW_LOG_CLEANUP_BATCH_SIZE", "12")
	t.Setenv("WORKFLOW_LOG_RETENTION_DAYS", "7")
	if c, err := LoadMaintenance(); err != nil || c.RunLogs.Batch != 12 || c.RunLogs.Days != 7 || len(c.RunLogs.Workflows) != 2 || c.RunLogs.Workflows[0] != one || c.RunLogs.Workflows[1] != two {
		t.Fatal(c, err)
	}
	for _, name := range []string{"WORKFLOW_LOG_CLEANUP_BATCH_SIZE", "WORKFLOW_LOG_RETENTION_DAYS"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "0")
			if _, err := LoadMaintenance(); err == nil {
				t.Fatal(name)
			}
		})
	}
}

func TestTiDBMaintenanceSettings(t *testing.T) {
	const create = "ENABLE_CREATE_TIDB_SERVERLESS_TASK"
	const job = "CREATE_TIDB_SERVICE_JOB_ENABLED"
	const status = "ENABLE_UPDATE_TIDB_SERVERLESS_STATUS_TASK"
	const target = "TIDB_SERVERLESS_NUMBER"
	check := func(n int, poll, valid bool) {
		t.Helper()
		cfg, err := LoadMaintenance()
		if (err == nil) != valid || valid && (cfg.TiDBIdleTarget != n || cfg.TiDBStatus != poll) {
			t.Fatal(cfg, err)
		}
	}
	for _, key := range []string{create, job, status, target} {
		t.Setenv(key, "")
	}
	check(0, false, true)
	t.Setenv(create, "yes")
	check(0, false, true)
	t.Setenv(status, "true")
	check(0, true, true)
	t.Setenv(job, "true")
	check(500, true, true)
	t.Setenv(target, "21")
	check(21, true, true)
	t.Setenv(target, "0")
	check(0, true, false)
	t.Setenv(create, "off")
	check(0, true, true)
	t.Setenv(job, "invalid")
	check(0, true, false)
}
