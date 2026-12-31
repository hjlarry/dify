package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	trigger "github.com/langgenius/dify/go-api/internal/trigger/domain"
	"golang.org/x/sync/errgroup"
)

func runMaintenance(ctx context.Context, b *backend.Backend, cfg config.Config, parallel int, logger *slog.Logger) error {
	c, err := config.LoadMaintenance()
	if err != nil {
		return err
	}
	group, ctx := errgroup.WithContext(ctx)
	schedule := db.Periodic{Cache: b.Storage.Redis, Prefix: cfg.RedisPrefix, Logger: logger}
	calendar := func(owner db.Periodic, name, pattern string, job func(context.Context) error) {
		group.Go(func() error {
			return owner.RunCalendar(ctx, name, func(base time.Time) (time.Time, error) {
				return trigger.Next(pattern, c.Zone, base)
			}, job)
		})
	}
	daily := func(name string, hour, days int, prune func(context.Context, time.Time) error) {
		calendar(schedule, name, fmt.Sprintf("0 %d */%d * *", hour, c.DayStep), func(work context.Context) error {
			return prune(work, time.Now().UTC().AddDate(0, 0, -days))
		})
	}
	if c.TraceSweep {
		calendar(schedule, "sweep_trace_payloads", "30 3 * * *", func(work context.Context) error {
			return telemetry.SweepPayloads(work, b.Objects, time.Now())
		})
	}
	if c.TiDBIdleTarget > 0 {
		calendar(schedule, "create_tidb_serverless_task", "0 * * * *", func(work context.Context) error {
			return b.Knowledge.RefillTiDB(work, c.TiDBIdleTarget)
		})
	}
	if c.TiDBStatus {
		group.Go(func() error {
			return schedule.Run(ctx, "update_tidb_serverless_status_task", 10*time.Minute, b.Knowledge.RefreshTiDB)
		})
	}
	if cfg.Marketplace && c.PluginUpgrades {
		calendar(schedule, "check_upgradable_plugin_task", "*/15 * * * *", func(work context.Context) error {
			return b.Providers.SchedulePluginUpgrades(work, time.Now().UTC().Truncate(time.Minute))
		})
		group.Go(func() error { return b.Providers.RunPluginUpgrades(ctx, parallel, logger) })
	}
	history := schedule
	history.LeaseTTL = c.History.LockTTL
	if c.RunLogs.Enabled {
		calendar(schedule, "clean_workflow_runlogs_precise", "0 2 * * *", func(work context.Context) error {
			return cleanRunLogs(work, b, c.RunLogs, time.Now().UTC(), logger)
		})
	}
	if c.History.Runs {
		calendar(history, "retention:clean_workflow_runs_task", "0 0 * * *", func(work context.Context) error {
			return cleanHistory(work, b, c.History, time.Now().UTC(), logger, commercial.WorkflowHistory)
		})
	}
	if c.History.Messages {
		calendar(history, "retention:clean_messages", fmt.Sprintf("0 4 */%d * *", c.DayStep), func(work context.Context) error {
			return cleanHistory(work, b, c.History, time.Now().UTC(), logger, commercial.MessageHistory)
		})
	}
	if c.NotifyDocuments {
		calendar(schedule, "mail_clean_document_notify_task", "0 10 * * 1", b.Knowledge.NotifyInactiveDocuments)
	}
	if c.OAuth {
		daily("clean_oauth_access_tokens_task", 5, c.OAuthDays, b.Console.Auth.Accounts.PruneOAuthSessions)
	}
	if c.Embeddings {
		daily("clean_embedding_cache_task", 2, c.SandboxDays, b.Knowledge.Store.PruneLegacyEmbeddings)
	}
	if c.UnusedDatasets {
		daily("clean_unused_datasets_task", 3, 0, func(work context.Context, now time.Time) error {
			return b.Knowledge.CleanInactiveDatasets(work, now.AddDate(0, 0, -c.SandboxDays), now.AddDate(0, 0, -c.ProDays))
		})
	}
	if c.TokenUsage > 0 {
		sessions := identity.NewSessions(b.Storage.Redis, cfg.RedisPrefix)
		group.Go(func() error {
			usage := schedule
			usage.RunAtStartup = true // Legacy markers expire after one hour.
			return usage.Run(ctx, "batch_update_api_token_last_used", c.TokenUsage, func(work context.Context) error {
				return sessions.FlushTokenUsage(work, b.Storage.PG)
			})
		})
	}
	if c.ConversationInterval > 0 {
		group.Go(func() error {
			return schedule.Run(ctx, "conversation_cleanup_sweeper", c.ConversationInterval, func(work context.Context) error {
				return b.Chats.Store.RecoverDeletions(work, c.ConversationBatch)
			})
		})
	}
	if c.TriggerInterval > 0 {
		group.Go(func() error {
			return schedule.Run(ctx, "trigger_provider_refresh", c.TriggerInterval, func(work context.Context) error {
				return b.Providers.ScanTriggerRenewals(work, c.TriggerBatch, parallel, c.TriggerCredentialLead, c.TriggerSubscriptionLead)
			})
		})
	}
	if interval := cfg.CommunityTelemetry.Interval; interval > 0 && cfg.Edition == "COMMUNITY" {
		group.Go(func() error {
			return schedule.Run(ctx, "community_telemetry_heartbeat", interval, func(work context.Context) error {
				return b.Console.Auth.CommunityHeartbeat(work, time.Now())
			})
		})
	}
	if m := c.Monitor; m.Interval > 0 {
		group.Go(func() error {
			return schedule.Run(ctx, "datasets-queue-monitor", m.Interval, func(work context.Context) error { return checkDatasetQueue(work, b, m, logger) })
		})
	}
	return group.Wait()
}

func checkDatasetQueue(ctx context.Context, b *backend.Backend, m config.QueueMonitor, logger *slog.Logger) error {
	pending, err := b.Knowledge.Store.PendingDatasetJobs(ctx)
	if err != nil {
		return err
	}
	if pending < m.Threshold {
		return nil
	}
	logger.WarnContext(ctx, "dataset queue threshold reached", "pending", pending, "threshold", m.Threshold)
	return b.Console.Auth.AlertDatasetQueue(ctx, m.Recipients, pending, m.Threshold, time.Now())
}
