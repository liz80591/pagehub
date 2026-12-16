package main

import (
	"bytes"
	"io"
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
