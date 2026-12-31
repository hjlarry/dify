package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	sources "github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

const (
	setupToolClient    = "setup-system-tool-oauth-client"
	setupTriggerClient = "setup-system-trigger-oauth-client"
	setupSourceClient  = "setup-datasource-oauth-client"
)

func runSystemOAuth(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	provider := f.String("provider", "", "provider name or organization/plugin/provider")
	input := f.String("client-params", "", "JSON object (omit for hidden prompt)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected OAuth client argument")
	}
	if err := promptOperator(ctx, os.Stdin, help, operatorField{"Provider name", provider, false}, operatorField{"Client params", input, true}); err != nil {
		return err
	}
	parse := domain.ParseID
	if command == setupToolClient {
		parse = domain.ToolID
	}
	key, err := parse(*provider)
	if err != nil {
		return errors.New("invalid OAuth provider")
	}
	params, err := crypto.ParseSystemParams([]byte(*input))
	if err != nil {
		return errors.New("invalid OAuth client parameters")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	var id string
	if command == setupSourceClient {
		store := sources.Store{Pool: conn.PG}
		id, err = store.ReplaceSystemSourceClient(ctx, knowledge.SourceProvider{Plugin: key.Plugin, Name: key.Name}, params)
	} else {
		store := repo.Store{Pool: conn.PG, Secret: cfg.SecretKey}
		id, err = store.SetSystemOAuthClient(ctx, domain.OAuthProvider{ID: key, Trigger: command == setupTriggerClient}, params)
	}
	if err != nil {
		return errors.New("could not save system OAuth client")
	}
	logger.InfoContext(ctx, "System OAuth client saved", "provider", key.String(), "id", id)
	return nil
}
