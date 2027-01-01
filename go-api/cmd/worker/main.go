package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	"github.com/langgenius/dify/go-api/internal/app/adapter"
	apps "github.com/langgenius/dify/go-api/internal/app/usecase"
	uploads "github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	triggerstore "github.com/langgenius/dify/go-api/internal/trigger/repo"
	triggers "github.com/langgenius/dify/go-api/internal/trigger/usecase"
)

var cutover = flag.String("cutover", "", "check database ownership or original Redis broker, then exit (database or redis)")
var pauses = flag.String("pauses", "", "check or import existing Python v1 pauses, then exit")

func main() {
	flag.Parse()
	invalidAudit := *cutover != "" && *cutover != "database" && *cutover != "redis"
	invalidPause := *pauses != "" && *pauses != "check" && *pauses != "import"
	command := maintenanceCommands[flag.Arg(0)]
	manual := command != nil && *cutover == "" && *pauses == ""
	if (flag.NArg() != 0 && !manual) || invalidAudit || invalidPause || (*cutover != "" && *pauses != "") {
		flag.Usage()
		os.Exit(2)
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	cfg, err := workerConfig(*cutover)
	if err != nil {
		stop()
		logger.Error("invalid worker configuration", "err", err)
		os.Exit(1)
	}
	if manual {
		err := command(ctx, cfg, logger, flag.Arg(0), flag.Args()[1:], os.Stderr)
		stop()
		if err != nil && !errors.Is(err, flag.ErrHelp) {
			if !errors.Is(err, errMaintenanceReported) {
				logger.Error("maintenance command failed", "command", flag.Arg(0), "err", err)
			}
			os.Exit(1)
		}
		return
	}
	err = run(ctx, cfg, logger)
	stop()
	if err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("worker failed to start or stopped unexpectedly", "err", err)
		os.Exit(1)
	}
	logger.Info("go-worker stopped cleanly")
}

// Cutover inventory must work while the other services are offline.
func workerConfig(audit string) (config.Config, error) {
	if audit == "" {
		return config.DeploymentFromEnv()
	}
	cfg := config.LoadFromEnv()
	if audit == "database" {
		var err error
		cfg.DatabaseURL, err = config.DatabaseURLFromEnv()
		return cfg, err
	}
	return cfg, nil
}

func run(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	switch *cutover {
	case "redis":
		return checkBroker(ctx, os.Getenv("CELERY_BROKER_URL"), cfg.RedisPrefix, logger)
	case "database":
		return checkDatabase(ctx, cfg.DatabaseURL, logger)
	}
	if cfg.DatabaseURL == "" || cfg.RedisURL == "" || cfg.SecretKey == "" {
		return errors.New("DATABASE_URL, REDIS_URL and SECRET_KEY are required for the worker")
	}
	b, err := backend.Open(ctx, cfg, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	if *pauses != "" {
		n, err := b.Workflows.ImportPauses(ctx, *pauses == "import")
		logger.Info("workflow pause migration", "mode", *pauses, "count", n)
		return err
	}
	n, _ := strconv.Atoi(cmp.Or(os.Getenv("CELERY_WORKER_CONCURRENCY"), os.Getenv("CELERY_WORKER_AMOUNT")))
	worker := usecase.Worker{Service: b.Knowledge, Logger: logger, Parallelism: max(1, n)}
	// Celery Beat owns shared schedules while the two runtimes coexist.
	// Continue to consume Go jobs, including interrupted trigger deliveries.
	ownsSchedules := cfg.EngineRouteKey == ""
	if ownsSchedules {
		if err := cfg.GuestCleanup.Validate(); err != nil {
			return err
		}
	} else {
		logger.Info("shared schedules delegated to Celery Beat")
	}
	logger.Info("go-worker starting", "edition", cfg.Edition, "parallelism", worker.Parallelism)
	graphs := b.Workflows.Worker()
	graphs.Parallelism = worker.Parallelism
	graphs.Drain = cfg.ShutdownTimeout
	group, work := errgroup.WithContext(ctx)
	group.Go(func() error { return worker.Run(work) })
	group.Go(func() error { return b.Apps.RunExternalAgents(work, worker.Parallelism, logger) })
	group.Go(func() error { return b.Telemetry.RunRetries(work, logger) })
	if b.Events != nil {
		group.Go(func() error { return b.Events.Run(work) })
	}
	if ownsSchedules {
		group.Go(func() error { return runMaintenance(work, b, cfg, worker.Parallelism, logger) })
	} else if cfg.Marketplace {
		group.Go(func() error { return b.Providers.RunPluginUpgrades(work, worker.Parallelism, logger) })
	}
	if c := cfg.GuestCleanup; ownsSchedules && c.Enabled {
		jobs := db.Periodic{Cache: b.Storage.Redis, Prefix: cfg.RedisPrefix, Logger: logger}
		group.Go(func() error {
			return jobs.Run(work, "go:retention:guest-connections", time.Duration(c.Minutes)*time.Minute, func(ctx context.Context) error {
				cutoff := time.Now().UTC().AddDate(0, 0, -c.Days)
				return b.Apps.SweepGuestConnections(ctx, cutoff, c.Batch, logger)
			})
		})
	}
	group.Go(func() error { return b.Apps.RunLogExports(work, worker.Parallelism, logger) })
	if cfg.Edition == "CLOUD" {
		group.Go(func() error { return b.Apps.RunArchives(work, logger) })
	}
	if cfg.Trace {
		traces := apps.TraceWorker{
			Queue: b.Apps.Apps, Vault: b.Apps.Vault, Exporter: adapter.NewTraceExporter(),
			Lease: cfg.Tracing.Lease, Wait: cfg.Tracing.Wait, MaxAttempts: cfg.Tracing.MaxAttempts,
			RetentionDays: cfg.Tracing.RetentionDays, Reconcile: ownsSchedules && cfg.Tracing.Reconcile, Parallelism: worker.Parallelism,
		}
		group.Go(func() error { return traces.Run(work, logger) })
	}
	if cfg.RBACEnabled {
		group.Go(func() error { return b.Console.Auth.RunAccessSync(work, logger) })
	}
	if cfg.Marketplace {
		group.Go(func() error { return b.Providers.RunPluginDefaults(work, logger) })
	}
	group.Go(func() error { return b.Console.Auth.RunAccountDeletion(work, logger) })
	if b.Console.Auth.Mail != nil {
		group.Go(func() error { return b.Console.Auth.RunAccountMail(work, logger) })
	}
	group.Go(func() error {
		cleaner := &uploads.Store{Pool: b.Storage.PG, Objects: b.Objects}
		return b.Chats.RunDeletions(work, cleaner, b.Objects, logger)
	})
	deletions := apps.DeletionWorker{Apps: b.Apps.Apps, Uploads: b.Knowledge.Store, Objects: b.Objects}
	switch cfg.Edition {
	case "ENTERPRISE":
		deletions.ClearAccess = func(ctx context.Context, _, app string) error {
			return b.Console.Auth.Enterprise.CleanupWebApp(ctx, app)
		}
	case "CLOUD":
		deletions.ClearAccess = func(ctx context.Context, tenant, _ string) error {
			return b.Console.Auth.Sessions.InvalidateBilling(ctx, tenant)
		}
	}
	group.Go(func() error { return deletions.Run(work, logger) })
	if cfg.Edition == "CLOUD" {
		group.Go(func() error { return deletions.RunNetworkCleanup(work, b.Console.Auth.SaaS, logger) })
	}
	group.Go(func() error { return graphs.Run(work) })
	events := triggerstore.Store{Pool: b.Storage.PG}
	poller := triggers.Poller{
		Dispatcher: triggers.Dispatcher{Store: events, Workflows: b.Workflows},
		Enabled:    ownsSchedules && cfg.SchedulePoller, Batch: cfg.ScheduleBatch, MaxPerTick: cfg.ScheduleMaxDispatch, Interval: cfg.SchedulePollInterval,
	}
	group.Go(func() error { return poller.Run(work, logger) })
	pluginWorker := triggers.PluginWorker{Plugins: triggers.Plugins{Store: events, Client: b.Daemon, Vault: b.Providers.Vault, TriggerURL: cfg.TriggerURL},
		Queue: events, Users: b.Tokens.Store, Admission: b.Workflows.Admission, Dispatcher: poller.Dispatcher, Timeout: cfg.PluginDaemonTimeout}
	group.Go(func() error { return pluginWorker.Run(work, logger) })
	if ownsSchedules && cfg.AgentMeteringEnabled {
		group.Go(func() error {
			return b.Workflows.RunSandboxMetering(work, b.Storage.Redis, cfg.RedisPrefix, cfg.MeteringInterval, logger)
		})
	}
	if b.Workflows.Runtime.Native.Backend != nil {
		if ownsSchedules {
			group.Go(func() error { return b.Workflows.RunCallRetirement(work, logger) })
		}
		group.Go(func() error { return b.Workflows.RunAgentCollection(work, logger) })
		group.Go(func() error {
			calls, err := b.Workflows.CallWorker()
			if err != nil {
				return err
			}
			return calls.Run(work, worker.Parallelism, logger)
		})
	}
	if ownsSchedules && b.Lifecycle != nil {
		jobs := db.Periodic{Cache: b.Storage.Redis, Prefix: cfg.RedisPrefix, Logger: logger}
		group.Go(func() error {
			return jobs.Run(work, "knowledge_fs_lifecycle_worker", cfg.SpaceLifecycle.Interval, b.Lifecycle.RunBatch)
		})
		group.Go(func() error {
			return jobs.Run(work, "knowledge_fs_upgrade_file_cleanup", cfg.SpaceLifecycle.Interval, b.Knowledge.Store.QueueDeferredUpgradeCleanup)
		})
		group.Go(func() error {
			return jobs.Run(work, "knowledge_fs_staged_upload_cleanup", cfg.SpaceLifecycle.Interval, func(ctx context.Context) error {
				return b.Knowledge.CleanupStagedDocuments(ctx, cfg.SpaceLifecycle.Batch)
			})
		})
		if b.Knowledge.Spaces != nil {
			group.Go(func() error {
				return jobs.Run(work, "go:knowledge_fs:upgrade-reconcile", 2*time.Second, func(ctx context.Context) error {
					return b.Knowledge.RunUpgradeReconciliation(ctx, cfg.SpaceLifecycle.Batch)
				})
			})
			group.Go(func() error {
				return jobs.Run(work, "go:knowledge_fs:upgrade", 2*time.Second, func(ctx context.Context) error {
					return b.Knowledge.RunUpgrades(ctx, cfg.SpaceLifecycle.Batch, b.Providers)
				})
			})
		}
	}
	if b.Lifecycle != nil && b.Knowledge.Spaces != nil {
		jobs := db.Periodic{Cache: b.Storage.Redis, Prefix: cfg.RedisPrefix, Logger: logger}
		group.Go(func() error {
			return jobs.Run(work, "go:knowledge_fs:first-source", 2*time.Second, func(ctx context.Context) error {
				return b.Knowledge.RunInitialSources(ctx, cfg.SpaceLifecycle.Batch, cfg.SpaceLifecycle.LeaseSeconds)
			})
		})
	}
	if b.Knowledge.Spaces != nil {
		jobs := db.Periodic{Cache: b.Storage.Redis, Prefix: cfg.RedisPrefix, Logger: logger}
		group.Go(func() error {
			return jobs.Run(work, "go:knowledge_fs:workflow-misses", 2*time.Second, func(ctx context.Context) error { return b.Knowledge.RunMisses(ctx, cfg.SpaceLifecycle.Batch) })
		})
		group.Go(func() error {
			return jobs.Run(work, "go:knowledge_fs:finish-source", 2*time.Second, func(ctx context.Context) error {
				return b.Knowledge.RunSourceFinishes(ctx, cfg.SpaceLifecycle.Batch)
			})
		})
	}
	if b.SpaceJobs != nil {
		group.Go(func() error { return runSpaceJobs(work, cfg.SpaceBackground, b.SpaceJobs, ownsSchedules, logger) })
	}
	if b.Knowledge.Spaces != nil {
		group.Go(func() error { return b.Chats.RunInvestigations(work, logger) })
	}
	err = group.Wait()
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return nil
	}
	return err
}
