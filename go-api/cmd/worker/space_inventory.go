package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

// Decode every line before starting a transaction. The unit of commit for a
// validated file is one workspace, so it can be retried after an interruption.
func readControlInputs[T any](path string, allowEmpty bool) ([]T, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("expected a readable --input JSONL file")
	}
	source, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = source.Close() }()
	reader := bufio.NewReader(source)
	var out []T
	for line := 1; ; line++ {
		raw, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		if len(bytes.TrimSpace(raw)) != 0 {
			item, e := control.ParseInput[T](raw)
			if e != nil {
				return nil, fmt.Errorf("line %d: %w", line, e)
			}
			out = append(out, item)
		}
		if err == io.EOF {
			break
		}
	}
	if len(out) == 0 && !allowEmpty {
		return nil, errors.New("expected at least one JSONL record")
	}
	return out, nil
}

func runControlInventory(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	input := f.String("input", "", "workspace inventory JSONL file")
	apply := f.Bool("apply", false, "persist the validated workspace records")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	items, err := readControlInputs[control.WorkspaceInventoryInput](*input, false)
	if err != nil {
		return err
	}
	var store repo.Store
	if *apply {
		conn, err := maintenanceDB(ctx, cfg)
		if err != nil {
			return err
		}
		defer conn.Close()
		store.Pool = conn.PG
	}
	for _, item := range items {
		if spaceAction(command) == "backfill" {
			var report control.BackfillReport
			if *apply {
				report, err = store.BackfillInventory(ctx, item)
			} else {
				report = item.ProjectBackfill()
			}
			if err != nil {
				return err
			}
			if err := spaceOutput(report); err != nil {
				return err
			}
			continue
		}
		replay := false
		if *apply {
			replay, err = store.StartInventory(ctx, item)
			if err != nil {
				return err
			}
		}
		if err := spaceOutput(item.Report(*apply, replay)); err != nil {
			return err
		}
	}
	return nil
}

func readControlInput[T any](path string) (T, error) {
	var item T
	items, err := readControlInputs[T](path, false)
	if err != nil {
		return item, err
	}
	if len(items) != 1 {
		return item, errors.New("expected exactly one JSONL record")
	}
	return items[0], nil
}
