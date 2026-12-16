// Package config parses and validates pagehub's command-line configuration.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"regexp"
)

// ErrUsage marks errors caused by bad command-line input (exit code 2).
var ErrUsage = errors.New("usage")

// Config is the validated configuration for `pagehub serve`.
type Config struct {
	DataDir    string // absolute path of the data directory
	ViewAddr   string // listen address of the read-only view server
	AdminAddr  string // listen address of the admin/API server
	PublicHost string // host used in generated URLs; empty = auto-detect
}

// DefaultDataDir returns the per-OS default data directory (design §6.5).
// The working directory is deliberately never used as a default.
func DefaultDataDir(goos string) string {
	switch goos {
	case "linux":
		return "/srv/pagehub"
	case "darwin":
		return "/usr/local/var/pagehub"
	}
	return ""
}

var hostnameRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

// Parse parses the flags that follow `serve`.
func Parse(args []string, goos string) (Config, error) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var c Config
	fs.StringVar(&c.DataDir, "data-dir", DefaultDataDir(goos), "data directory")
	fs.StringVar(&c.ViewAddr, "view-addr", ":8765", "view server listen address")
	fs.StringVar(&c.AdminAddr, "admin-addr", ":8766", "admin server listen address")
	fs.StringVar(&c.PublicHost, "public-host", "", "host/IP used in generated URLs (default: auto-detect)")
	if err := fs.Parse(args); err != nil {
		return Config{}, fmt.Errorf("%w: %v", ErrUsage, err)
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("%w: unexpected argument %q", ErrUsage, fs.Arg(0))
	}
	if err := c.validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

func (c Config) validate() error {
	if c.DataDir == "" {
		return fmt.Errorf("%w: --data-dir is required on this OS", ErrUsage)
	}
	if !filepath.IsAbs(c.DataDir) {
		return fmt.Errorf("%w: --data-dir must be an absolute path, got %q", ErrUsage, c.DataDir)
	}
	if c.PublicHost != "" && !validPublicHost(c.PublicHost) {
		return fmt.Errorf("%w: --public-host must be a bare IPv4 address or hostname (no scheme, port or path), got %q", ErrUsage, c.PublicHost)
	}
	vp, err := listenPort("--view-addr", c.ViewAddr)
	if err != nil {
		return err
	}
	ap, err := listenPort("--admin-addr", c.AdminAddr)
	if err != nil {
		return err
	}
	if vp == ap && vp != 0 {
		return fmt.Errorf("%w: --view-addr and --admin-addr must use different ports (both %d)", ErrUsage, vp)
	}
	return nil
}

// listenPort parses the port of a listen address the same way net.Listen
// does, so "09000", "9000" and service names compare as numbers.
func listenPort(flagName, addr string) (int, error) {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, fmt.Errorf("%w: %s %q: %v", ErrUsage, flagName, addr, err)
	}
	n, err := net.LookupPort("tcp", p)
	if err != nil || n < 0 || n > 65535 {
		return 0, fmt.Errorf("%w: %s %q: invalid port", ErrUsage, flagName, addr)
	}
	return n, nil
}

func validPublicHost(h string) bool {
	if ip := net.ParseIP(h); ip != nil {
		return ip.To4() != nil && !ip.IsUnspecified()
	}
	return hostnameRE.MatchString(h)
}
