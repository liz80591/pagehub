package main

import (
	"bytes"
	"strings"
	"testing"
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
