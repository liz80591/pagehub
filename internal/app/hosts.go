package app

import (
	"net"
	"os"
	"strings"
)

// allowedHost decides which Host headers the admin port accepts (§17.1).
// DNS rebinding needs an attacker-controlled name, so any IP literal is
// fine; names are limited to localhost, this machine's hostname (plain and
// .local) and --public-host.
func allowedHost(publicHost string) func(string) bool {
	names := map[string]bool{"localhost": true}
	if publicHost != "" {
		names[strings.ToLower(publicHost)] = true
	}
	if hn, err := os.Hostname(); err == nil && hn != "" {
		hn = strings.ToLower(strings.TrimSuffix(hn, "."))
		names[hn] = true
		short, _, _ := strings.Cut(hn, ".")
		names[short] = true
		names[short+".local"] = true
	}
	return func(h string) bool {
		h = strings.TrimSuffix(strings.ToLower(h), ".")
		if net.ParseIP(h) != nil {
			return true
		}
		return names[h]
	}
}
