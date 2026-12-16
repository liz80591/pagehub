package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"

	"pagehub/internal/app"
	"pagehub/internal/config"
	"pagehub/internal/install"
)

// newInstaller is replaced in tests.
var newInstaller = func(stdout io.Writer, dryRun bool) *install.Installer {
	self, _ := os.Executable()
	return &install.Installer{
		GOOS: runtime.GOOS, EUID: os.Geteuid(), DryRun: dryRun, Out: stdout, Self: self,
		Run: func(name string, args ...string) error {
			cmd := exec.Command(name, args...)
			cmd.Stdout, cmd.Stderr = stdout, stdout
			return cmd.Run()
		},
		Chown:  os.Lchown,
		Lookup: install.LookupUser,
	}
}

func runInstall(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	user := fs.String("user", install.DefaultUser(runtime.GOOS), "account the service runs as")
	dry := fs.Bool("dry-run", false, "only print what would be done")
	// The serve flags are validated by the same parser serve uses.
	var serveArgs []string
	for _, name := range []string{"data-dir", "view-addr", "admin-addr", "public-host"} {
		n := name
		fs.Func(n, "", func(v string) error { serveArgs = append(serveArgs, "--"+n, v); return nil })
	}
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		fmt.Fprintf(stderr, "usage: pagehub install [--user USER] [--data-dir DIR] [--view-addr :8765] [--admin-addr :8766] [--public-host HOST] [--dry-run]\n")
		return 2
	}
	cfg, err := config.Parse(serveArgs, runtime.GOOS)
	if err != nil {
		fmt.Fprintf(stderr, "pagehub: %v\n", err)
		return 2
	}
	in := newInstaller(stdout, *dry)
	if err := in.Install(install.Options{DataDir: cfg.DataDir, ViewAddr: cfg.ViewAddr, AdminAddr: cfg.AdminAddr, PublicHost: cfg.PublicHost, User: *user}); err != nil {
		fmt.Fprintf(stderr, "pagehub: %v\n", err)
		return 1
	}
	return 0
}

func runUninstall(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dry := fs.Bool("dry-run", false, "only print what would be done")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		fmt.Fprintf(stderr, "usage: pagehub uninstall [--dry-run]\n")
		return 2
	}
	if err := newInstaller(stdout, *dry).Uninstall(); err != nil {
		fmt.Fprintf(stderr, "pagehub: %v\n", err)
		return 1
	}
	return 0
}

func runBackup(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDir := fs.String("data-dir", config.DefaultDataDir(runtime.GOOS), "data directory")
	var dest string
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		dest, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil || dest == "" || fs.NArg() > 0 || *dataDir == "" {
		fmt.Fprintf(stderr, "usage: pagehub backup <dest-dir> [--data-dir DIR]\n（服務必須先停止）\n")
		return 2
	}
	m, err := app.Backup(context.Background(), *dataDir, dest, version)
	if err != nil {
		fmt.Fprintf(stderr, "pagehub: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "備份完成：%s（%d 個頁面、%d 個檔案、%d bytes）\n", dest, m.Pages, m.Files, m.Bytes)
	return 0
}
