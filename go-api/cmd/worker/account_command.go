package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/identity"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

const (
	resetEmailCommand    = "reset-email"
	resetPasswordCommand = "reset-password"
	// libs.helper.email accepts Unicode letters and numbers in dot-atoms.
	accountAtom = `[\pL\pN_!#$%&'*+\-/=?^_` + "`" + `{|}~]+`
)

var accountAddress = regexp.MustCompile(`^` + accountAtom + `(?:\.` + accountAtom + `)*@(?:[\pL\pN_-]+\.)+[\pL\pN_-]{2,}$`)

func runAccountReset(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	password := command == resetPasswordCommand
	field := "email"
	if password {
		field = "password"
	}
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	email := f.String("email", "", "current account email")
	value := f.String("new-"+field, "", "new "+field+" (defaults to prompt)")
	confirm := f.String(field+"-confirm", "", "confirm new "+field)
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected account reset arguments")
	}
	if err := promptOperator(ctx, os.Stdin, help, operatorField{"Email", email, false}, operatorField{"New " + field, value, password}, operatorField{"Confirm " + field, confirm, password}); err != nil {
		return err
	}
	*email = strings.TrimSpace(*email)
	if *email == "" {
		return errors.New("account email is required")
	}
	if strings.TrimSpace(*value) != strings.TrimSpace(*confirm) {
		return errors.New("new " + field + " and confirmation do not match")
	}
	if password {
		if !domain.ValidPassword(*value) {
			return domain.ErrInvalidPassword
		}
	} else {
		*value = strings.ToLower(strings.TrimSpace(*value))
		if !accountAddress.MatchString(*value) || utf8.RuneCountInString(*value) > 255 {
			return errors.New("invalid new email")
		}
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	accounts := repo.New(conn.PG, cfg.StoragePath)
	a, err := accounts.OperatorAccount(ctx, *email)
	if err != nil {
		return err
	}
	if password {
		c := usecase.Console{Config: cfg, Accounts: accounts, Sessions: repo.NewSessions(conn.Redis, cfg.RedisPrefix)}
		if err = c.ResetManagedPassword(ctx, a.ID, a.Email, *value); err != nil {
			return err
		}
		logger.InfoContext(ctx, "Password reset successfully.", "account_id", a.ID)
		return nil
	}
	if err = accounts.SetOperatorEmail(ctx, a, *value); err != nil {
		return err
	}
	logger.InfoContext(ctx, "Email updated successfully.", "account_id", a.ID)
	return nil
}

func runCreateTenant(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	email := f.String("email", "", "tenant account email")
	name := f.String("name", "", "workspace name")
	lang := f.String("language", "", "account language (defaults to en-US)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected tenant arguments")
	}
	fields := []operatorField{{"Email", email, false}}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fields = append(fields, operatorField{"Workspace name", name, false}, operatorField{"Language (en-US)", lang, false})
	}
	if err := promptOperator(ctx, os.Stdin, help, fields...); err != nil {
		return err
	}
	*email = strings.ToLower(strings.TrimSpace(*email))
	*name = strings.TrimSpace(*name)
	if !accountAddress.MatchString(*email) || utf8.RuneCountInString(*email) > 255 {
		return errors.New("invalid account email")
	}
	if !utf8.ValidString(*name) || utf8.RuneCountInString(*name) > 255 {
		return errors.New("invalid workspace name")
	}
	saas, enterprise, err := httpclient.New(cfg)
	if err != nil {
		return err
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	err = conn.OpenStorage(ctx, cfg)
	if err != nil {
		return err
	}
	console, _ := identity.Register(nil, cfg, conn, saas, enterprise)
	for range 100 {
		var password [16]byte
		if _, err = rand.Read(password[:]); err != nil {
			return err
		}
		secret := base64.RawURLEncoding.EncodeToString(password[:])
		if !domain.ValidPassword(secret) {
			continue
		}
		if err = console.Auth.CreateTenant(ctx, *email, *name, *lang, secret); err != nil {
			return err
		}
		_, err = fmt.Fprintf(os.Stdout, "Account and tenant created.\nAccount: %s\nPassword: %s\n", *email, secret)
		return err
	}
	return errors.New("could not generate an initial account password")
}

func runBuilderOrigin(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	confirmed := f.Bool("confirm-before-cutover", false, "confirm legacy writers have stopped and new writers have not started")
	if err := f.Parse(args); err != nil {
		return err
	}
	if !*confirmed || f.NArg() != 0 {
		return errors.New("stop legacy writers before cutover and pass --confirm-before-cutover")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	lease, err := maintenanceLease(ctx, conn, cfg, "db_upgrade_lock", time.Minute)
	if err != nil {
		return err
	}
	if lease == nil {
		return errors.New("a database migration is already running, retry before writer cutover")
	}
	defer lease.Release()
	n, err := repo.New(conn.PG, cfg.StoragePath).BackfillBuilderOrigins(lease.Context)
	logger.InfoContext(ctx, "Builder origin backfill", "updated", n)
	return err
}
