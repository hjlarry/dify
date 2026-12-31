package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func runFileUsage(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	id := f.String("file-id", "", "file UUID")
	key := f.String("key", "", "storage key")
	src := f.String("src", "", "table.column pattern with % and _ wildcards")
	limit := f.Int64("limit", 100, "page size")
	offset := f.Int64("offset", 0, "number of results to skip")
	asJSON := f.Bool("json", false, "write JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *limit < 0 || *offset < 0 {
		return errors.New("expected non-negative limit and offset")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.Store{Pool: conn.PG}
	report, missing, err := store.FileUsage(ctx, *id, *key, *src, *offset, *limit)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		if missing != "" {
			return enc.Encode(map[string]string{"error": missing})
		}
		return enc.Encode(report)
	}
	// bufio.Writer retains the first formatting or write error until Flush.
	out := bufio.NewWriter(os.Stdout)
	if missing != "" {
		_, _ = fmt.Fprintln(out, missing+".")
		return out.Flush()
	}
	_, _ = fmt.Fprintf(out, "Found %d file usages (showing %d results)\n\n", report.Total, len(report.Usages))
	if len(report.Usages) == 0 {
		_, _ = fmt.Fprintln(out, "No file usages found matching the specified criteria.")
		return out.Flush()
	}
	const row = "%-50s %-40s %-40s %-60s\n"
	_, _ = fmt.Fprintf(out, row, "Src (Table.Column)", "Record ID", "File ID", "Storage Key")
	_, _ = fmt.Fprintln(out, strings.Repeat("-", 190))
	for _, item := range report.Usages {
		_, _ = fmt.Fprintf(out, row, item.Source, item.RecordID, item.FileID, item.Key)
	}
	if end := report.Offset + int64(len(report.Usages)); end < report.Total {
		_, _ = fmt.Fprintf(out, "\nShowing %d-%d of %d results\nUse --offset %d to see next page\n", report.Offset+1, end, report.Total, end)
	}
	return out.Flush()
}
