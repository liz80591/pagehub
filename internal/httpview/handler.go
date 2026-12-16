// Package httpview serves published pages read-only on the view port. It
// never reads or sets cookies and offers no write operations (design §5).
package httpview

import "net/http"

// New returns the view handler. M0: placeholder; M1a serves real pages.
func New() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if r.Method == http.MethodGet {
			w.Write([]byte("pagehub view (M0)\n"))
		}
	})
}
