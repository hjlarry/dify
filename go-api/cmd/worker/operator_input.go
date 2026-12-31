package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

type operatorField struct {
	label  string
	value  *string
	secret bool
}

// A command can ask more than one question. Retain buffered input between
// confirmations when the operator supplies answers through a pipe.
type operatorConsole struct {
	in      io.Reader
	out     io.Writer
	scanner *bufio.Scanner
}

func newOperatorConsole(in io.Reader, out io.Writer) operatorConsole {
	return operatorConsole{in: in, out: out, scanner: bufio.NewScanner(in)}
}

func promptOperator(ctx context.Context, in io.Reader, out io.Writer, fields ...operatorField) error {
	return newOperatorConsole(in, out).prompt(ctx, fields...)
}

// The worker catches SIGTERM and SIGINT. Always restore the terminal on
// the main goroutine, even if a read is blocked when shutdown starts.
func (c operatorConsole) prompt(ctx context.Context, fields ...operatorField) (retErr error) {
	var tty *term.Terminal
	in, out, scanner := c.in, c.out, c.scanner
	fd := -1
	if f, ok := in.(*os.File); ok {
		fd = int(f.Fd())
	}
	for _, field := range fields {
		if *field.value != "" {
			continue
		}
		if tty == nil && fd >= 0 && term.IsTerminal(fd) {
			state, err := term.MakeRaw(fd)
			if err != nil {
				return err
			}
			defer func() {
				if err := term.Restore(fd, state); err != nil {
					retErr = errors.Join(retErr, err)
				}
			}()
			tty = term.NewTerminal(struct {
				io.Reader
				io.Writer
			}{in, out}, "")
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
				if _, err := fmt.Fprint(out, label); err != nil {
					a.err = err
				} else if scanner.Scan() {
					a.text = scanner.Text()
				} else {
					a.err = scanner.Err()
					if a.err == nil {
						a.err = io.EOF
					}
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

func confirmOperator(ctx context.Context, in io.Reader, out io.Writer, prompt string) error {
	return newOperatorConsole(in, out).confirm(ctx, prompt)
}

func (c operatorConsole) confirm(ctx context.Context, prompt string) error {
	var line string
	if err := c.prompt(ctx, operatorField{label: prompt + " [y/N]", value: &line}); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	default:
		return errors.New("operation cancelled")
	}
}
