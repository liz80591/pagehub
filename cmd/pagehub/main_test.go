package main

import (
	"bytes"
	"io"
	"os/user"
	"strings"
	"testing"

	"pagehub/internal/auth"
)

func TestRunExitCodes(t *testing.T) {
	var out, errb bytes.Buffer
	if c := run([]string{"version"}, &out, &errb); c != 0 || !strings.Contains(out.String(), version) {
		t.Fatal(c, out.String())
	}
	if c := run([]string{"bogus"}, &out, &errb); c != 2 {
		t.Fatal(c)
	}
	if c := run(nil, &out, &errb); c != 2 {
		t.Fatal("no subcommand", c)
	}
	if c := run([]string{"serve", "--public-host", "http://x"}, &out, &errb); c != 2 {
		t.Fatal(c)
	}
}

func TestAdminCreateAndSetPassword(t *testing.T) {
	auth.Cost = 4
	dir := t.TempDir()
	answers := []string{"secret-pass-1", "secret-pass-1"}
	readPassword = func(string, io.Writer) (string, error) {
		a := answers[0]
		answers = answers[1:]
		return a, nil
	}
	var out, errb strings.Builder
	if c := run([]string{"admin", "create", "boss", "--display-name", "老闆", "--data-dir", dir}, &out, &errb); c != 0 {
		t.Fatalf("create: %d %s", c, errb.String())
	}
	answers = []string{"secret-pass-1", "secret-pass-1"}
	if c := run([]string{"admin", "create", "boss", "--data-dir", dir}, &out, &errb); c != 1 || !strings.Contains(errb.String(), "已經存在") {
		t.Fatalf("duplicate: %d %q", c, errb.String())
	}
	answers = []string{"new-pass-22", "mismatch-x"}
	errb.Reset()
	if c := run([]string{"admin", "set-password", "boss", "--data-dir", dir}, &out, &errb); c != 1 || !strings.Contains(errb.String(), "不一致") {
		t.Fatalf("mismatch: %d %q", c, errb.String())
	}
	answers = []string{"new-pass-22", "new-pass-22"}
	if c := run([]string{"admin", "set-password", "boss", "--data-dir", dir}, &out, &errb); c != 0 {
		t.Fatalf("set-password: %d %s", c, errb.String())
	}
	answers = []string{"new-pass-22", "new-pass-22"}
	errb.Reset()
	if c := run([]string{"admin", "set-password", "ghost", "--data-dir", dir}, &out, &errb); c != 1 || !strings.Contains(errb.String(), "找不到") {
		t.Fatalf("unknown user: %d %q", c, errb.String())
	}
	if c := run([]string{"admin", "create"}, &out, &errb); c != 2 {
		t.Fatalf("usage: %d", c)
	}
}

func TestInstallCommandDryRun(t *testing.T) {
	var out, errb strings.Builder
	if c := run([]string{"install", "--dry-run", "--user", currentUser(t), "--data-dir", "/srv/x", "--public-host", "10.0.0.8"}, &out, &errb); c != 0 {
		t.Fatalf("dry run: %d %s", c, errb.String())
	}
	if !strings.Contains(out.String(), "--dry-run") || !strings.Contains(out.String(), "/srv/x") {
		t.Fatalf("output: %s", out.String())
	}
	errb.Reset()
	if c := run([]string{"install", "--dry-run", "--data-dir", "relative"}, &out, &errb); c != 2 {
		t.Fatalf("bad data dir: %d", c)
	}
	if c := run([]string{"uninstall", "--dry-run"}, &out, &errb); c != 0 {
		t.Fatalf("uninstall dry run: %d %s", c, errb.String())
	}
}

func currentUser(t *testing.T) string {
	u, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	return u.Username
}

func TestBackupCommand(t *testing.T) {
	var out, errb strings.Builder
	dir := t.TempDir()
	dest := t.TempDir() + "/bk"
	// A data dir without a database (typo) must not "succeed" (Codex M5).
	if c := run([]string{"backup", dest, "--data-dir", dir}, &out, &errb); c != 1 || !strings.Contains(errb.String(), "沒有 pagehub 資料庫") {
		t.Fatalf("empty source: %d %s", c, errb.String())
	}
	if c := run([]string{"backup"}, &out, &errb); c != 2 {
		t.Fatalf("usage: %d", c)
	}
}
