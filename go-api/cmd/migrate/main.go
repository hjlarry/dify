// Command migrate is a one-shot deployment job. It needs only PostgreSQL.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/migrations"
)

func main() {
	mode := flag.String("mode", migrations.Check, "install on empty database, upgrade from 1.21.1, or check")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	dsn, err := config.DatabaseURLFromEnv()
	if err == nil {
		err = migrations.ApplyURL(ctx, dsn, *mode)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Dify Go schema is current")
}
