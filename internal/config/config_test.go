package config

import (
	"errors"
	"testing"
)

func TestParseDefaults(t *testing.T) {
	c, err := Parse(nil, "linux")
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != "/srv/pagehub" || c.ViewAddr != ":8765" || c.AdminAddr != ":8766" || c.PublicHost != "" {
		t.Fatalf("%+v", c)
	}
	c, _ = Parse(nil, "darwin")
	if c.DataDir != "/usr/local/var/pagehub" {
		t.Fatal(c.DataDir)
	}
}

func TestParseUnsupportedOSRequiresDataDir(t *testing.T) {
	if _, err := Parse(nil, "windows"); !errors.Is(err, ErrUsage) {
		t.Fatal("want usage error when no default data dir")
	}
	if _, err := Parse([]string{"--data-dir", "/x/data"}, "windows"); err != nil {
		t.Fatal(err)
	}
}

func TestParseRejectsRelativeDataDir(t *testing.T) {
	if _, err := Parse([]string{"--data-dir", "data"}, "linux"); !errors.Is(err, ErrUsage) {
		t.Fatal("relative data dir must be rejected")
	}
}

func TestParseRejectsBadPublicHost(t *testing.T) {
	for _, h := range []string{"http://10.0.0.8", "10.0.0.8:8765", "host/x", "u@host", "0.0.0.0", "bad_host!"} {
		if _, err := Parse([]string{"--public-host", h}, "linux"); !errors.Is(err, ErrUsage) {
			t.Errorf("%q accepted", h)
		}
	}
	for _, h := range []string{"10.0.0.8", "pagehub.local", "pc-01"} {
		if _, err := Parse([]string{"--public-host", h}, "linux"); err != nil {
			t.Errorf("%q: %v", h, err)
		}
	}
}

func TestParseRejectsSameAddr(t *testing.T) {
	if _, err := Parse([]string{"--view-addr", ":9000", "--admin-addr", "0.0.0.0:9000"}, "linux"); !errors.Is(err, ErrUsage) {
		t.Fatal("same port must be rejected")
	}
}

func TestParseRejectsUnknownFlagAndBadAddr(t *testing.T) {
	if _, err := Parse([]string{"--nope"}, "linux"); !errors.Is(err, ErrUsage) {
		t.Fatal("unknown flag must be usage error")
	}
	if _, err := Parse([]string{"--view-addr", "8765"}, "linux"); !errors.Is(err, ErrUsage) {
		t.Fatal("addr without colon must be usage error")
	}
}

func TestParseRejectsEquivalentPorts(t *testing.T) {
	for _, pair := range [][2]string{{":9000", "127.0.0.1:09000"}, {":http", ":80"}} {
		if _, err := Parse([]string{"--view-addr", pair[0], "--admin-addr", pair[1]}, "linux"); !errors.Is(err, ErrUsage) {
			t.Errorf("%v accepted", pair)
		}
	}
	if _, err := Parse([]string{"--view-addr", ":99999"}, "linux"); !errors.Is(err, ErrUsage) {
		t.Error("out-of-range port accepted")
	}
}
