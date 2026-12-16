// Command pagehub is the intranet HTML publishing service.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"pagehub/internal/app"
	"pagehub/internal/config"
)

// version is injected by the Makefile: -ldflags "-X main.version=...".
var version = "dev"

const usage = `usage:
  pagehub serve [--data-dir DIR] [--view-addr :8765] [--admin-addr :8766] [--public-host HOST]
  pagehub admin create <username> [--display-name NAME] [--data-dir DIR]
  pagehub admin set-password <username> [--data-dir DIR]
  pagehub backup <dest-dir> [--data-dir DIR]              (service must be stopped)
  sudo pagehub install [--user USER] [serve flags] [--dry-run]
  sudo pagehub uninstall [--dry-run]                       (keeps data)
  pagehub version
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// run returns the process exit code: 0 ok, 1 runtime error, 2 usage error.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "version":
		fmt.Fprintf(stdout, "pagehub %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return 0
	case "serve":
		cfg, err := config.Parse(args[1:], runtime.GOOS)
		if err != nil {
			fmt.Fprintf(stderr, "pagehub: %v\n\n%s", err, usage)
			return 2
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		log := slog.New(slog.NewTextHandler(stderr, nil))
		if err := app.Run(ctx, app.Options{Config: cfg, Logger: log, Version: version}); err != nil {
			fmt.Fprintf(stderr, "pagehub: %v\n", err)
			return 1
		}
		return 0
	case "install":
		return runInstall(args[1:], stdout, stderr)
	case "uninstall":
		return runUninstall(args[1:], stdout, stderr)
	case "backup":
		return runBackup(args[1:], stdout, stderr)
	case "admin":
		return runAdmin(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	fmt.Fprintf(stderr, "pagehub: unknown command %q\n\n%s", args[0], usage)
	return 2
}
