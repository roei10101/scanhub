// Command scanhub runs the scanhub API server, the scan worker, the
// database migrations or a password reset, depending on its first argument.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/roei10101/scanhub/internal/config"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `usage: scanhub <command>

commands:
  serve                   run the HTTP API
  worker                  run scans from the job queue
  migrate                 apply database migrations and exit
  reset-password <email>  give an account a temporary password and print it
  version                 print the version

Configuration is read from SCANHUB_* environment variables; see the README.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	cmd := args[0]
	var email string // the only argument any command takes
	if cmd == "reset-password" && len(args) == 2 {
		email = args[1]
	} else if cmd == "reset-password" || len(args) != 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch cmd {
	case "version":
		fmt.Fprintln(stdout, "scanhub", version)
		return 0
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	case "serve", "worker", "migrate", "reset-password":
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", cmd, usage)
		return 2
	}

	log := slog.New(slog.NewJSONHandler(stderr, nil)).With("component", cmd, "version", version)
	cfg, err := config.Load()
	if err != nil {
		log.Error("invalid configuration", "err", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch cmd {
	case "serve":
		err = serve(ctx, cfg, log)
	case "worker":
		err = work(ctx, cfg, log)
	case "migrate":
		err = migrate(ctx, cfg, log)
	case "reset-password":
		err = resetPassword(ctx, cfg, email, stdout)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Error("exiting", "err", err)
		return 1
	}
	return 0
}
