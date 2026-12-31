package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func migrationIndexes(raw string, values []string) ([]string, error) {
	if strings.EqualFold(strings.TrimSpace(raw), "all") {
		return values, nil
	}
	var result []string
	seen := map[string]bool{}
	for part := range strings.SplitSeq(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		i, err := strconv.Atoi(part)
		if err != nil || i < 1 || i > len(values) {
			return nil, fmt.Errorf("invalid selection %q, enter numbers from 1 to %d or all", part, len(values))
		}
		value := values[i-1]
		if !seen[value] {
			result = append(result, value)
			seen[value] = true
		}
	}
	return result, nil
}

func (c operatorConsole) choice(ctx context.Context, label, fallback string, options ...string) (string, error) {
	if fallback != "" {
		label += " [" + fallback + "]"
	}
	for {
		var value string
		if err := c.prompt(ctx, operatorField{label: label, value: &value}); err != nil {
			return "", err
		}
		value = cmp.Or(strings.TrimSpace(value), fallback)
		if len(options) == 0 || slices.Contains(options, value) {
			return value, nil
		}
		if _, err := fmt.Fprintln(c.out, "Choose one of", strings.Join(options, ", ")); err != nil {
			return "", err
		}
	}
}

func (c operatorConsole) yes(ctx context.Context, label string, defaultYes bool) (bool, error) {
	fallback := "n"
	if defaultYes {
		fallback = "y"
	}
	for {
		answer, err := c.choice(ctx, label+" (y/n)", fallback)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(answer) {
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		default:
			if _, err := fmt.Fprintln(c.out, "Enter y or n."); err != nil {
				return false, err
			}
		}
	}
}

func (c operatorConsole) migrationApps(ctx context.Context, store migration.Catalog) (migration.Selection, error) {
	var sel migration.Selection
	sources, err := store.MigrationWorkspaces(ctx, migration.Workspace{})
	if err != nil {
		return sel, err
	}
	if len(sources) == 0 {
		return sel, errors.New("no tenants found")
	}
	if _, err := fmt.Fprintln(c.out, "Source tenants"); err != nil {
		return sel, err
	}
	for i, w := range sources {
		if _, err := fmt.Fprintf(c.out, "%d. %s (%s)\n", i+1, w.Name, w.ID); err != nil {
			return sel, err
		}
	}
	raw, err := c.choice(ctx, "Select one source tenant by number", "1")
	if err != nil {
		return sel, err
	}
	i, err := strconv.Atoi(raw)
	if err != nil || i < 1 || i > len(sources) {
		return sel, errors.New("invalid tenant selection")
	}
	sel.Source = sources[i-1].Workspace
	apps, err := store.MigrationApps(ctx, sel.Source.ID, migration.Apps{All: true})
	if err != nil {
		return sel, err
	}
	if len(apps) == 0 {
		return sel, errors.New("no workflow or advanced-chat apps found in this workspace")
	}
	ids := make([]string, len(apps))
	for i, a := range apps {
		if _, err := fmt.Fprintf(c.out, "%d. %s [%s] (%s)\n", i+1, a.Name, a.Mode, a.ID); err != nil {
			return sel, err
		}
		ids[i] = a.ID
	}
	raw, err = c.choice(ctx, "Select apps by number, comma-separated numbers, or all", "all")
	if err != nil {
		return sel, err
	}
	sel.Apps.IDs, err = migrationIndexes(raw, ids)
	if err != nil {
		return sel, err
	}
	sel.References, err = c.yes(ctx, "Automatically export referenced tools?", true)
	return sel, err
}

func (c operatorConsole) migrationTools(ctx context.Context, options []migration.ToolOption, deps []migration.Dependency) (migration.Tools, []string, error) {
	var extra migration.Tools
	var summary []string
	auto := map[string]bool{}
	index := make(map[[2]string]migration.ToolOption)
	for _, o := range options {
		for _, ref := range []string{o.ID, o.Name, o.Alias} {
			if ref != "" {
				index[[2]string{o.Kind, ref}] = o
			}
		}
	}
	for _, d := range deps {
		if d.Kind == migration.Plugin {
			continue
		}
		o, ok := index[[2]string{d.Kind, d.ID}]
		if !ok {
			o = index[[2]string{d.Kind, d.Name}]
		}
		if o.ID != "" {
			d.Name, d.ID = o.Name, o.ID
		}
		if label := d.Description(); !auto[label] {
			auto[label] = true
			line := "[auto] " + label
			if _, err := fmt.Fprintln(c.out, line); err != nil {
				return extra, nil, err
			}
			summary = append(summary, line)
		}
	}
	manual, err := c.yes(ctx, "Export additional tools manually?", false)
	if err != nil || !manual {
		return extra, summary, err
	}
	for _, category := range []struct {
		kind, label string
		keys        *[]string
	}{
		{migration.API, "Custom API tools", &extra.API},
		{migration.WorkflowTool, "Workflow tools", &extra.Workflow},
		{migration.MCP, "MCP tools", &extra.MCP},
	} {
		if _, err := fmt.Fprintln(c.out, category.label); err != nil {
			return extra, nil, err
		}
		var ids []string
		labels := map[string]string{}
		for _, o := range options {
			if o.Kind != category.kind {
				continue
			}
			key := o.ID
			if o.Kind == migration.API {
				key = o.Name
			}
			ids = append(ids, key)
			labels[key] = migration.Dependency{Kind: o.Kind, ID: o.ID, Name: o.Name}.Description()
			marker := "[ ]"
			if auto[labels[key]] {
				marker = "[auto]"
			}
			if _, err := fmt.Fprintf(c.out, "%d. %s %s (%s)\n", len(ids), marker, o.Name, cmp.Or(o.Alias, o.ID)); err != nil {
				return extra, nil, err
			}
		}
		if len(ids) == 0 {
			if _, err := fmt.Fprintln(c.out, "none"); err != nil {
				return extra, nil, err
			}
			continue
		}
		answer, err := c.choice(ctx, "Select numbers, all, or press Enter to skip", "")
		if err != nil {
			return extra, nil, err
		}
		selected, err := migrationIndexes(answer, ids)
		if err != nil {
			return extra, nil, err
		}
		*category.keys = selected
		for _, id := range selected {
			if !auto[labels[id]] {
				summary = append(summary, "[manual] "+labels[id])
			}
		}
	}
	return extra, summary, nil
}

func (c operatorConsole) migrationOptions(ctx context.Context, sel *migration.Selection) error {
	if _, err := fmt.Fprintln(c.out, "Including secrets writes private workflow variables, API credentials, MCP addresses and headers to the package."); err != nil {
		return err
	}
	var err error
	sel.Secrets, err = c.yes(ctx, "Include secrets in output JSON?", false)
	if err != nil {
		return err
	}
	sel.Import.CreateToken, err = c.yes(ctx, "Create or reuse app API tokens during import?", false)
	if err != nil {
		return err
	}
	sel.Import.IDStrategy, err = c.choice(ctx, "Import ID strategy (preserve-id, generate-new-id)", "preserve-id", "preserve-id", "generate-new-id")
	if err != nil {
		return err
	}
	sel.Import.Conflict, err = c.choice(ctx, "Import conflict strategy (fail, skip, update)", "update", "fail", "skip", "update")
	return err
}

func (c operatorConsole) migrationOutput(ctx context.Context) (string, bool, error) {
	path, err := c.choice(ctx, "Output path", time.Now().Format("migration-data-20060102-150405.json"))
	if err != nil {
		return "", false, err
	}
	switch strings.ToLower(path) {
	case "y", "yes", "n", "no":
		return "", false, errors.New("output must be a file path")
	}
	_, err = os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, false, nil
	}
	if err != nil {
		return "", false, err
	}
	overwrite, err := c.yes(ctx, "Output file exists. Overwrite?", false)
	if err == nil && !overwrite {
		err = fmt.Errorf("output file already exists: %s", path)
	}
	return path, overwrite, err
}

func runMigrationWizard(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	b, err := backend.Open(ctx, cfg, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	if b.Storage.PG == nil {
		return errors.New("app migration requires PostgreSQL")
	}
	c := newOperatorConsole(os.Stdin, os.Stdout)
	sel, err := c.migrationApps(ctx, b.Apps.Apps)
	if err != nil {
		return err
	}
	preview, err := b.Apps.PrepareMigration(ctx, sel)
	if err != nil {
		return err
	}
	options, err := b.Apps.Apps.MigrationToolOptions(ctx, sel.Source.ID)
	if err != nil {
		return err
	}
	extra, summary, err := c.migrationTools(ctx, options, preview.Discovered)
	if err != nil {
		return err
	}
	if err := c.migrationOptions(ctx, &sel); err != nil {
		return err
	}
	path, overwrite, err := c.migrationOutput(ctx)
	if err != nil {
		return err
	}
	if sel.Secrets {
		// Do not decrypt variables for the preview. After opt-in, ensure
		// the sources for provider discovery are still the same.
		private, err := b.Apps.PrepareMigration(ctx, sel)
		if err != nil {
			return err
		}
		if !slices.Equal(private.Discovered, preview.Discovered) {
			return errors.New("workflow dependencies changed during selection, restart export")
		}
		preview = private
	} else {
		preview.Package.Metadata.Import = sel.Import
		for _, app := range preview.Package.Workflows {
			app["create_app_api_token_on_import"] = sel.Import.CreateToken
		}
	}
	if _, err := fmt.Fprintf(c.out, "\nMigration export summary\nsource tenant: %s\nselected apps: %d\n", sel.Source.Name, len(preview.Package.Workflows)); err != nil {
		return err
	}
	for _, app := range preview.Package.Workflows {
		if _, err := fmt.Fprintf(c.out, "- %s (%s)\n", app["name"], app["id"]); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(c.out, "auto referenced tools: %t\n", sel.References); err != nil {
		return err
	}
	for _, line := range summary {
		if _, err := fmt.Fprintln(c.out, line); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(c.out, "include secrets: %t\ncreate app api token on import: %t\nid strategy: %s\nconflict strategy: %s\noutput path: %s\n", sel.Secrets, sel.Import.CreateToken, sel.Import.IDStrategy, sel.Import.Conflict, path); err != nil {
		return err
	}
	confirmed, err := c.yes(ctx, "Write migration package?", true)
	if err != nil {
		return err
	}
	if !confirmed {
		return errors.New("operation cancelled")
	}
	return saveMigrationExport(ctx, b, preview, extra, path, overwrite)
}
