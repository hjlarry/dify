package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/repo/retention"
	"github.com/langgenius/dify/go-api/migrations"
)

const (
	messageCommand  = "clean-expired-messages"
	workflowCommand = "clean-workflow-runs"
)

// A failed check may already have emitted its complete machine-readable report.
var errMaintenanceReported = errors.New("maintenance check failed")

type maintenanceFunc func(context.Context, config.Config, *slog.Logger, string, []string, io.Writer) error

var maintenanceCommands = map[string]maintenanceFunc{
	"upgrade-db":                       runUpgradeDB,
	"knowledge-fs-control-space":       runSpaceManagement,
	"vdb-migrate":                      runVectorMigration,
	"app-migration-wizard":             runMigrationWizard,
	"import-app-migration":             runMigrationImport,
	"export-app-migration":             runMigrationExport,
	"app-migration-template":           runAppMigrationTemplate,
	"add-qdrant-index":                 runQdrantIndex,
	"old-metadata-migration":           runMetadataMigration,
	"rbac-migrate-agent-permissions":   runRBACAgents,
	"rbac-migrate-dataset-permissions": runRBACDatasets,
	"rbac-migrate-member-roles":        runRBACMembers,
	"rbac-retry-resource-access":       runRetryAccess,
	"data-migrate":                     runDataMigrate,
	messageCommand:                     runCleanup, workflowCommand: runCleanup,
	archiveCommand: runArchive, archivePlanCommand: runArchive,
	archiveBackfillCommand:                runArchiveBackfill,
	accountBackfillCommand:                runAccountBackfill,
	resetEmailCommand:                     runAccountReset,
	resetPasswordCommand:                  runAccountReset,
	"reset-encrypt-key-pair":              runKeyReset,
	"provision-deployment-credential-key": runDeploymentKey,
	"fix-app-site-missing":                runAppMaintenance,
	"convert-to-agent-apps":               runAppMaintenance,
	"finalize-builder-origin-backfill":    runBuilderOrigin,
	"backfill-plugin-auto-upgrade":        runPluginUpgradeBackfill,
	setupToolClient:                       runSystemOAuth, setupTriggerClient: runSystemOAuth, setupSourceClient: runSystemOAuth,
	"extract-plugins":                  runPluginInventory,
	"extract-unique-identifiers":       runUniquePlugins,
	"install-plugins":                  runInstallPlugins,
	"migrate-oss":                      runStorageMigration,
	"clear-orphaned-file-records":      runOrphanRecords,
	"remove-orphaned-files-on-storage": runOrphanStorage,
	"file-usage":                       runFileUsage,
	"transform-datasource-credentials": runTransformSources,
	"migrate-data-for-plugin":          runProviderMigration,
	"create-tenant":                    runCreateTenant,
	freeLogCommand:                     runFreeLogs,
	orphanDraftCommand:                 runDraftCleanup,
	logExportCommand:                   runLogExport,
	archiveDeleteCommand:               runArchiveMaintenance, archiveRestoreCommand: runArchiveMaintenance,
}

type cleanupOptions struct {
	start, before time.Time
	batch, grace  int
	dry           bool
}

func cleanupTime(raw string) (time.Time, error) {
	for _, format := range []string{time.DateOnly, "2006-01-02T15:04:05"} {
		if v, err := time.Parse(format, raw); err == nil && len(raw) == len(format) && v.Year() > 0 {
			return v, nil
		}
	}
	return time.Time{}, errors.New("use a UTC date YYYY-MM-DD or timestamp YYYY-MM-DDTHH:MM:SS")
}

func parseCleanup(command string, args []string, now time.Time, grace int, help io.Writer) (cleanupOptions, error) {
	var p cleanupOptions
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(help)
	var start, end string
	var before, from, to *int
	flags.StringVar(&start, "start-from", "", "UTC lower bound, inclusive")
	flags.StringVar(&end, "end-before", "", "UTC upper bound, exclusive")
	flags.BoolVar(&p.dry, "dry-run", false, "preview counts without deleting")
	number := func(key string, dst **int, description string) {
		flags.Func(key, description, func(raw string) error {
			n, err := strconv.ParseInt(raw, 10, 32)
			if err != nil || n < 0 {
				return fmt.Errorf("invalid --%s, expected a nonnegative integer", key)
			}
			v := int(n)
			*dst = &v
			return nil
		})
	}
	var size, period *int
	number("batch-size", &size, "records per batch")
	number("from-days-ago", &from, "inclusive lower bound in days ago")
	number("before-days", &before, "expire records older than this many days")
	switch command {
	case messageCommand:
		p.batch = 1000
		p.grace = 21
		number("graceful-period", &period, "Cloud grace period after expiry in days (21)")
	case workflowCommand:
		p.batch = 200
		p.grace = grace
		number("days", &before, "alias of --before-days (30)")
		number("to-days-ago", &to, "exclusive upper bound in days ago")
	default:
		return p, errors.New("unknown cleanup command")
	}
	if err := flags.Parse(args); err != nil {
		return p, err
	}
	if flags.NArg() != 0 {
		return p, errors.New("unexpected cleanup arguments")
	}
	if size != nil {
		p.batch = *size
	}
	if period != nil {
		p.grace = *period
	}
	if p.batch == 0 {
		return p, errors.New("batch size must be positive")
	}
	explicit := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "start-from" || f.Name == "end-before" {
			explicit = true
		}
	})
	now = now.UTC()
	switch {
	case explicit:
		if start == "" || end == "" || before != nil || from != nil || to != nil {
			return p, errors.New("absolute cleanup requires both --start-from and --end-before without day offsets")
		}
		var err error
		if p.start, err = cleanupTime(start); err != nil {
			return p, err
		}
		if p.before, err = cleanupTime(end); err != nil {
			return p, err
		}
	case command == workflowCommand && (from != nil || to != nil):
		if from == nil || to == nil || before != nil {
			return p, errors.New("supply --from-days-ago and --to-days-ago together without --before-days")
		}
		p.start = now.AddDate(0, 0, -*from)
		p.before = now.AddDate(0, 0, -*to)
	default:
		days := 30
		if before != nil {
			days = *before
		} else if command == messageCommand {
			return p, errors.New("provide --before-days or an absolute message window")
		}
		p.before = now.AddDate(0, 0, -days)
		if from != nil {
			p.start = now.AddDate(0, 0, -*from)
		}
	}
	if p.start.Year() < 1 || !p.before.After(p.start) {
		return p, errors.New("invalid cleanup window")
	}
	return p, nil
}

func runUpgradeDB(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if err := migrations.ApplyURL(ctx, cfg.DatabaseURL, migrations.ForDeployment(migrations.Upgrade, cfg.EngineRouteKey != "")); err != nil {
		return err
	}
	logger.Info("Database migration successful!")
	return nil
}

func maintenanceDB(ctx context.Context, cfg config.Config) (*db.Connections, error) {
	if cfg.DatabaseURL == "" {
		return nil, errors.New("DATABASE_URL is required for maintenance")
	}
	conn, err := db.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err = migrations.Apply(ctx, conn.PG, migrations.ForDeployment(migrations.Check, cfg.EngineRouteKey != "")); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func maintenanceLease(ctx context.Context, conn *db.Connections, cfg config.Config, key string, ttl time.Duration) (*db.Lease, error) {
	if cfg.RedisPrefix != "" {
		key = cfg.RedisPrefix + ":" + key
	}
	return db.TryLease(ctx, conn.Redis, key, ttl)
}

func cleanupLease(ctx context.Context, conn *db.Connections, cfg config.Config, key string, ttl time.Duration) (*db.Lease, error) {
	lease, err := maintenanceLease(ctx, conn, cfg, key, ttl)
	if err == nil && lease == nil {
		err = errors.New("another cleanup is running")
	}
	return lease, err
}

func historyPolicy(ctx context.Context, cfg config.Config, grace int) (commercial.HistoryPolicy, error) {
	var billing commercial.RetentionBilling
	if cfg.Edition == "CLOUD" {
		var err error
		billing, _, err = httpclient.New(cfg)
		if err != nil {
			return commercial.HistoryPolicy{}, err
		}
	}
	return commercial.NewHistoryPolicy(ctx, cfg.Edition, billing, grace)
}

func runCleanup(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	limits, err := config.LoadHistoryLimits()
	if err != nil {
		return err
	}
	p, err := parseCleanup(command, args, time.Now(), limits.GraceDays, help)
	if err != nil {
		return err
	}
	store, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer store.Close()
	if !p.dry {
		key := "retention:clean_messages"
		if command == workflowCommand {
			key = "retention:clean_workflow_runs_task"
		}
		lease, err := cleanupLease(ctx, store, cfg, key, limits.LockTTL)
		if err != nil {
			return err
		}
		defer lease.Release()
		ctx = lease.Context
	}
	policy, err := historyPolicy(ctx, cfg, p.grace)
	if err != nil {
		return err
	}
	h := retention.History{Pool: store.PG, Policy: policy, Start: p.start, Before: p.before, Batch: int32(p.batch), MaxInterval: limits.MaxInterval, DryRun: p.dry}
	var r retention.Result
	if command == messageCommand {
		r, err = h.CleanMessages(ctx)
	} else {
		r, err = h.CleanWorkflowRuns(ctx)
	}
	logger.InfoContext(ctx, "history cleanup", "command", command, "dry_run", p.dry, "complete", err == nil, "start_from", p.start, "end_before", p.before,
		"scanned", r.Scanned, "eligible", r.Eligible, "deleted", r.Deleted, "workflow_counts", r.Related)
	return err
}
