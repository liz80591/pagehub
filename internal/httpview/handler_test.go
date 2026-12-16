package httpview

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"pagehub/internal/store"
	"pagehub/internal/store/storetest"
)

type fixture struct {
	db    *store.DB
	sites string
	h     http.Handler
}

func write(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// newFixture: folder em; page em/q4 (index.html entry, revision 3);
// page r (entry 報告.html); top-level page x with uncommon assets.
func newFixture(t *testing.T) *fixture {
	db := storetest.New(t)
	sites := t.TempDir()
	u := storetest.AddUser(t, db, "wang", "user")
	em := storetest.AddNode(t, db, "em", "folder", nil, u)
	storetest.AddPage(t, db, "em/q4", &em, u, "index.html", 3)
	storetest.AddPage(t, db, "r", nil, u, "報告.html", 5)
	storetest.AddPage(t, db, "x", nil, u, "index.html", 7)

	write(t, filepath.Join(sites, "em/q4/index.html"), "<title>Q4</title>hello")
	write(t, filepath.Join(sites, "em/q4/detail/index.html"), "detail")
	write(t, filepath.Join(sites, "em/q4/img/a.png"), "PNG")
	write(t, filepath.Join(sites, "em/q4/é.css"), "nfc")
	write(t, filepath.Join(sites, "r/報告.html"), "report")
	write(t, filepath.Join(sites, "x/index.html"), "x")
	write(t, filepath.Join(sites, "x/data.unknownext"), "bin")
	write(t, filepath.Join(sites, "secret.txt"), "TOP SECRET") // outside any page
	h := New(Deps{DB: db, SitesDir: sites, Mu: &sync.RWMutex{}, AdminURL: func() string { return "http://10.0.0.8:8766/" }})
	return &fixture{db: db, sites: sites, h: h}
}

func (f *fixture) do(t *testing.T, method, target string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://view"+target, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	if rec.Header().Get("Set-Cookie") != "" {
		t.Fatalf("%s %s set a cookie", method, target)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("%s %s missing nosniff", method, target)
	}
	return rec
}

func TestHomeIsHelpPageWithoutListing(t *testing.T) {
	f := newFixture(t)
	rec := f.do(t, "GET", "/", map[string]string{"Cookie": "pagehub_session=abc"})
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "http://10.0.0.8:8766/") || strings.Contains(body, "em/q4") {
		t.Fatalf("home: %d %s", rec.Code, body)
	}
}

func TestNotFoundCases(t *testing.T) {
	f := newFixture(t)
	for _, p := range []string{"/em", "/em/", "/nope/", "/em/nope/", "/secret.txt", "/EM/q4/", "/_static/x",
		"/em/q4/img/", "/em/q4/missing.html", "/a/b/c/d/e/f"} {
		if rec := f.do(t, "GET", p, nil); rec.Code != 404 {
			t.Errorf("GET %s = %d; want 404", p, rec.Code)
		} else if !strings.Contains(rec.Body.String(), "找不到這個頁面") {
			t.Errorf("GET %s: not the 404 page", p)
		}
	}
}

func TestTraversalNeverEscapes(t *testing.T) {
	f := newFixture(t)
	for _, p := range []string{
		"/em/q4/%2e%2e/%2e%2e/secret.txt", "/em/q4/..%2f..%2fsecret.txt", "/em/q4/%2F..%2Fsecret.txt",
		"/em/q4/a%5c..%5c..%5csecret.txt", "/em/q4/%00", "/em/q4/../../secret.txt", "/em/q4//index.html",
		"/em/q4/./index.html", "/em/q4/%252e%252e/secret.txt", "/em/q4/img/..",
	} {
		rec := f.do(t, "GET", p, nil)
		if rec.Code == 200 || strings.Contains(rec.Body.String(), "TOP SECRET") {
			t.Errorf("GET %s = %d %q", p, rec.Code, rec.Body.String())
		}
	}
}

func TestPageRouting(t *testing.T) {
	f := newFixture(t)
	rec := f.do(t, "GET", "/em/q4?x=1", nil)
	if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "/em/q4/?x=1" {
		t.Fatalf("add slash: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = f.do(t, "GET", "/r/", nil)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/r/%E5%A0%B1%E5%91%8A.html" {
		t.Fatalf("entry redirect: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = f.do(t, "GET", "/r/%E5%A0%B1%E5%91%8A.html", nil)
	if rec.Code != 200 || rec.Body.String() != "report" {
		t.Fatalf("entry: %d %q", rec.Code, rec.Body.String())
	}
	rec = f.do(t, "GET", "/em/q4/detail/", nil)
	if rec.Code != 200 || rec.Body.String() != "detail" {
		t.Fatalf("subdir index: %d %q", rec.Code, rec.Body.String())
	}
	rec = f.do(t, "GET", "/em/q4/detail", nil)
	if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "/em/q4/detail/" {
		t.Fatalf("subdir slash: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	// NFD-encoded reference finds the NFC file.
	rec = f.do(t, "GET", "/em/q4/e%CC%81.css", nil)
	if rec.Code != 200 || rec.Body.String() != "nfc" || rec.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Fatalf("nfd: %d %q %q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"))
	}
}

func TestServedHeaders(t *testing.T) {
	f := newFixture(t)
	rec := f.do(t, "GET", "/em/q4/", nil)
	h := rec.Header()
	if rec.Code != 200 || rec.Body.String() != "<title>Q4</title>hello" {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
	if h.Get("Content-Type") != "text/html; charset=utf-8" || h.Get("Cache-Control") != "no-cache" || h.Get("ETag") == "" || h.Get("Last-Modified") != "" {
		t.Fatalf("headers: %v", h)
	}
	if ct := f.do(t, "GET", "/x/data.unknownext", nil).Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("unknown type: %q", ct)
	}
	if rec := f.do(t, "HEAD", "/em/q4/img/a.png", nil); rec.Code != 200 || rec.Body.Len() != 0 || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("HEAD: %d %d %q", rec.Code, rec.Body.Len(), rec.Header().Get("Content-Type"))
	}
	if rec := f.do(t, "GET", "/em/q4/img/a.png", map[string]string{"Range": "bytes=0-1"}); rec.Code != 206 || rec.Body.String() != "PN" {
		t.Fatalf("Range: %d %q", rec.Code, rec.Body.String())
	}
	for _, m := range []string{"POST", "PUT", "DELETE", "OPTIONS"} {
		rec := f.do(t, m, "/em/q4/", nil)
		if rec.Code != 405 || rec.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s = %d", m, rec.Code)
		}
	}
}

func TestConditionalRequestsUseETagOnly(t *testing.T) {
	f := newFixture(t)
	etag := f.do(t, "GET", "/em/q4/", nil).Header().Get("ETag")
	if rec := f.do(t, "GET", "/em/q4/", map[string]string{"If-None-Match": etag}); rec.Code != 304 {
		t.Fatalf("If-None-Match: %d", rec.Code)
	}
	if rec := f.do(t, "GET", "/em/q4/", map[string]string{"If-Modified-Since": "Fri, 01 Jan 2100 00:00:00 GMT"}); rec.Code != 200 {
		t.Fatalf("If-Modified-Since only: %d", rec.Code)
	}
	// Overwrite with same-size content and a new revision: the old ETag no longer matches.
	write(t, filepath.Join(f.sites, "em/q4/index.html"), "<title>Q5</title>hello")
	if _, err := f.db.Exec(`UPDATE page_details SET revision = 9 WHERE node_id = (SELECT id FROM nodes WHERE path='em/q4')`); err != nil {
		t.Fatal(err)
	}
	rec := f.do(t, "GET", "/em/q4/", map[string]string{"If-None-Match": etag})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Q5") || rec.Header().Get("ETag") == etag {
		t.Fatalf("after overwrite: %d %q", rec.Code, rec.Body.String())
	}
	// Different assets of the same revision have different ETags.
	if f.do(t, "GET", "/em/q4/detail/", nil).Header().Get("ETag") == rec.Header().Get("ETag") {
		t.Fatal("asset ETags collide")
	}
}

func TestRedirectsAreNotCached(t *testing.T) {
	f := newFixture(t)
	for _, p := range []string{"/em/q4", "/r/", "/em/q4/detail"} {
		rec := f.do(t, "GET", p, nil)
		if rec.Code/100 != 3 || rec.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: %d cache=%q", p, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
}

func TestUnavailableStopsServingContent(t *testing.T) {
	f := newFixture(t)
	broken := true
	f.h = New(Deps{DB: f.db, SitesDir: f.sites, Mu: &sync.RWMutex{}, Unavailable: func() bool { return broken }})
	if rec := f.do(t, "GET", "/em/q4/", nil); rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "hello") {
		t.Fatalf("broken store served content: %d", rec.Code)
	}
	broken = false
	if rec := f.do(t, "GET", "/em/q4/", nil); rec.Code != 200 {
		t.Fatalf("healthy: %d", rec.Code)
	}
}
