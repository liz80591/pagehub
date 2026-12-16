package app

import "testing"

func TestAllowedHost(t *testing.T) {
	ok := allowedHost("pagehub.corp")
	for _, h := range []string{"10.0.0.8", "127.0.0.1", "::1", "localhost", "pagehub.corp", "PAGEHUB.CORP."} {
		if !ok(h) {
			t.Errorf("%q refused", h)
		}
	}
	for _, h := range []string{"evil.example", "10.0.0.8.nip.io", "", "pagehub.corp.evil.example"} {
		if ok(h) {
			t.Errorf("%q accepted", h)
		}
	}
}
