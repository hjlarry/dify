package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"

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

type accountField struct {
	label  string
	value  *string
	secret bool
}

// The worker catches SIGTERM and SIGINT. Always restore the terminal on
// the main goroutine, even if a read is blocked when shutdown starts.
func promptAccount(ctx context.Context, out io.Writer, fields ...accountField) error {
	var tty *term.Terminal
	scanner := bufio.NewScanner(os.Stdin)
	fd := int(os.Stdin.Fd())
	for _, field := range fields {
		if *field.value != "" {
			continue
		}
		if tty == nil && term.IsTerminal(fd) {
			state, err := term.MakeRaw(fd)
			if err != nil {
				return err
			}
			defer term.Restore(fd, state)
			tty = term.NewTerminal(struct {
				io.Reader
				io.Writer
			}{os.Stdin, out}, "")
		}
		type answer struct {
			text string
			err  error
		}
		done := make(chan answer, 1)
		go func() {
			label := field.label + ": "
			var a answer
			if tty == nil {
				fmt.Fprint(out, label)
				if scanner.Scan() {
					a.text = scanner.Text()
				} else {
					a.err = fmt.Errorf("missing %s", field.label)
				}
			} else if field.secret {
				a.text, a.err = tty.ReadPassword(label)
			} else {
				tty.SetPrompt(label)
				a.text, a.err = tty.ReadLine()
			}
			done <- a
		}()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case a := <-done:
			if a.err != nil {
				return a.err
			}
			*field.value = a.text
		}
	}
	return nil
}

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
	if err := promptAccount(ctx, help, accountField{"Email", email, false}, accountField{"New " + field, value, password}, accountField{"Confirm " + field, confirm, password}); err != nil {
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
