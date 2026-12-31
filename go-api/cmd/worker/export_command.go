package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

const logExportCommand = "export-app-logs"

type logExportOptions struct {
	id, filename   string
	agent, storage bool
	filters        domain.ExportFilters
}

func parseLogExport(args []string, help io.Writer) (logExportOptions, error) {
	var o logExportOptions
	f := flag.NewFlagSet(logExportCommand, flag.ContinueOnError)
	f.SetOutput(help)
	app := f.String("app-id", "", "app UUID")
	agent := f.String("agent-id", "", "Agent UUID")
	start := f.String("start-from", "", "inclusive UTC date or time")
	end := f.String("end-before", "", "required exclusive UTC date or time")
	f.StringVar(&o.filename, "filename", "", "output path or storage key")
	f.BoolVar(&o.storage, "use-cloud-storage", false, "publish to the configured file storage")
	f.StringVar(&o.filters.Annotation, "annotation-status", "all", "all, annotated or not_annotated")
	ids := func(dst *[]string) func(string) error {
		return func(raw string) error {
			id, err := uuid.Parse(raw)
			if err != nil {
				return errors.New("expected a UUID")
			}
			if !slices.Contains(*dst, id.String()) {
				*dst = append(*dst, id.String())
			}
			return nil
		}
	}
	f.Func("end-user-id", "internal end-user UUID (repeatable)", ids(&o.filters.Users))
	f.Func("account-id", "account UUID (repeatable)", ids(&o.filters.Accounts))
	if err := f.Parse(args); err != nil {
		return o, err
	}
	set := map[string]bool{}
	f.Visit(func(x *flag.Flag) { set[x.Name] = true })
	if f.NArg() != 0 || set["app-id"] == set["agent-id"] {
		return o, errors.New("choose one of --app-id and --agent-id")
	}
	o.agent = set["agent-id"]
	raw := *app
	if o.agent {
		raw = *agent
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return o, errors.New("invalid target UUID")
	}
	o.id = id.String()
	until, err := cleanupTime(*end)
	if err != nil || until.IsZero() {
		return o, errors.New("--end-before requires YYYY-MM-DD or YYYY-MM-DDTHH:MM:SS")
	}
	o.filters.End = &until
	if set["start-from"] {
		from, err := cleanupTime(*start)
		if err != nil || !from.Before(until) {
			return o, errors.New("--start-from must precede --end-before")
		}
		o.filters.Start = &from
	}
	if !slices.Contains([]string{"all", "annotated", "not_annotated"}, o.filters.Annotation) {
		return o, errors.New("invalid annotation status")
	}
	base := filepath.Base(o.filename)
	if base == "." || base == ".." || strings.HasSuffix(o.filename, "/") {
		return o, errors.New("--filename must point to a file")
	}
	if o.storage && (!filepath.IsLocal(o.filename) || strings.Contains(o.filename, "\\") || slices.Contains(strings.Split(o.filename, "/"), "..")) {
		return o, errors.New("storage keys must be relative and cannot include parent directories")
	}
	if !o.storage {
		if info, err := os.Stat(o.filename); err == nil && info.IsDir() {
			return o, errors.New("--filename is a directory")
		}
	}
	if !strings.EqualFold(filepath.Ext(base), ".csv") {
		o.filename += ".csv"
	}
	o.filters.Sort = "-created_at"
	return o, nil
}

func (o logExportOptions) configure(t *domain.ExportTask) error {
	if t.Kind != "conversation" && o.filters.Annotation != "all" {
		return errors.New("--annotation-status applies only to conversation logs")
	}
	t.Filters = o.filters
	if t.Kind != "agent" {
		// Console conversation and workflow readers use inclusive timestamps.
		last := o.filters.End.Add(-time.Microsecond)
		t.Filters.End = &last
	}
	return nil
}

// The temporary file must be on the destination filesystem for an
// atomic rename. Storage consumes a rewound file after successful flush.
func publishLogExport(ctx context.Context, o logExportOptions, storage blob.Store, write func(io.Writer) error) error {
	var dir string
	if !o.storage {
		dir = filepath.Dir(o.filename)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	file, err := os.CreateTemp(dir, ".dify-logs-*.csv")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err = write(file); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if o.storage {
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		return storage.CreateFrom(ctx, o.filename, file)
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), o.filename)
}

func runLogExport(ctx context.Context, cfg config.Config, logger *slog.Logger, _ string, args []string, help io.Writer) error {
	o, err := parseLogExport(args, help)
	if err != nil {
		return err
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := &repo.Store{Pool: conn.PG}
	task, err := store.OperatorLogTarget(ctx, o.id, o.agent)
	if err != nil {
		return err
	}
	if err = o.configure(&task); err != nil {
		return err
	}
	var storage blob.Store
	if o.storage {
		storage, err = blob.Open(ctx, cfg.StoragePath)
		if err != nil {
			return err
		}
	}
	svc := usecase.Service{Apps: store}
	var written atomic.Int64
	start := time.Now()
	logger = logger.With("target", o.id, "kind", task.Kind)
	done := make(chan struct{})
	defer close(done)
	go func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				logger.InfoContext(ctx, "exporting logs", "rows", written.Load(), "seconds", time.Since(start).Seconds())
			case <-done:
				return
			}
		}
	}()
	err = publishLogExport(ctx, o, storage, func(w io.Writer) error {
		return svc.WriteLogCSV(ctx, task, w, &written)
	})
	if err == nil {
		logger.InfoContext(ctx, "exported logs", "rows", written.Load(), "seconds", time.Since(start).Seconds(), "filename", o.filename)
	}
	return err
}
