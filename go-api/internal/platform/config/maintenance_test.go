package config

import (
	"testing"
	"time"
)

func TestMaintenanceSettings(t *testing.T) {
	keys := []string{"LOG_TZ", "CELERY_BEAT_SCHEDULER_TIME", "ENABLE_CLEAN_OAUTH_ACCESS_TOKENS_TASK", "OAUTH_ACCESS_TOKEN_RETENTION_DAYS", "ENABLE_CLEAN_EMBEDDING_CACHE_TASK", "PLAN_SANDBOX_CLEAN_DAY_SETTING", "ENABLE_API_TOKEN_LAST_USED_UPDATE_TASK", "API_TOKEN_LAST_USED_UPDATE_INTERVAL", "ENABLE_CONVERSATION_CLEANUP_TASK", "CONVERSATION_CLEANUP_TASK_INTERVAL", "CONVERSATION_CLEANUP_BATCH_SIZE"}
	for _, key := range keys {
		t.Setenv(key, "")
	}
	m, err := LoadMaintenance()
	if err != nil || m.ConversationInterval != 5*time.Minute || m.ConversationBatch != 100 || m.TokenUsage != 30*time.Minute || !m.OAuth || m.Embeddings || m.OAuthDays != 30 || m.SandboxDays != 30 || m.DayStep != 1 || m.Zone != "UTC" {
		t.Fatal(m, err)
	}
	t.Setenv("CONVERSATION_CLEANUP_TASK_INTERVAL", "9")
	t.Setenv("CONVERSATION_CLEANUP_BATCH_SIZE", "32")
	t.Setenv("API_TOKEN_LAST_USED_UPDATE_INTERVAL", "7")
	t.Setenv("LOG_TZ", "Asia/Shanghai")
	t.Setenv("CELERY_BEAT_SCHEDULER_TIME", "3")
	t.Setenv("ENABLE_CLEAN_EMBEDDING_CACHE_TASK", "yes")
	t.Setenv("PLAN_SANDBOX_CLEAN_DAY_SETTING", "60")
	t.Setenv("OAUTH_ACCESS_TOKEN_RETENTION_DAYS", "45")
	m, err = LoadMaintenance()
	if err != nil || m.ConversationInterval != 9*time.Minute || m.ConversationBatch != 32 || m.TokenUsage != 7*time.Minute || !m.Embeddings || m.OAuthDays != 45 || m.SandboxDays != 60 || m.DayStep != 3 || m.Zone != "Asia/Shanghai" {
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
	t.Setenv("ENABLE_CONVERSATION_CLEANUP_TASK", "off")
	t.Setenv("ENABLE_API_TOKEN_LAST_USED_UPDATE_TASK", "false")
	t.Setenv("ENABLE_CLEAN_OAUTH_ACCESS_TOKENS_TASK", "off")
	t.Setenv("OAUTH_ACCESS_TOKEN_RETENTION_DAYS", "0")
	if m, err = LoadMaintenance(); err != nil || m.OAuth || m.TokenUsage != 0 || m.ConversationInterval != 0 {
		t.Fatal(m, err)
	}
}
