// Package httpview serves published pages read-only on the view port. It
// never reads or sets cookies, lists nothing and offers no writes (§5, §15.5).
package httpview

import (
	"crypto/sha1"
	"fmt"
	"html/template"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"pagehub/internal/content"
	"pagehub/internal/store"
)

// Deps are the view handler's dependencies.
type Deps struct {
	DB       *store.DB
	SitesDir string
	// Mu is the global content lock; the view holds it shared only while
	// looking up a page and opening a file (§15.5).
	Mu       *sync.RWMutex
	AdminURL func() string // admin base URL for the help page link
	// Unavailable reports that disk and DB may disagree; content is then
	// refused (503) until restart. Checked under the content lock.
	Unavailable func() bool
	Logger      *slog.Logger
}

type handler struct{ Deps }

// New returns the view handler.
func New(d Deps) http.Handler {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	return &handler{d}
}

var pageSegment = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	esc := r.URL.EscapedPath()
	if esc == "/" || esc == "" {
		h.home(w)
		return
	}
	segs, trailing, ok := splitPath(esc)
	if !ok {
		h.notFound(w)
		return
	}
	var prefixes []string
	for i := 1; i <= len(segs) && i <= content.MaxPageDepth; i++ {
		if !pageSegment.MatchString(segs[i-1]) {
			break
		}
		prefixes = append(prefixes, strings.Join(segs[:i], "/"))
	}

	h.Mu.RLock()
	if h.Unavailable != nil && h.Unavailable() {
		h.Mu.RUnlock()
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "服務維護中，請稍後再試。", http.StatusServiceUnavailable)
		return
	}
	f, page, redirect, err := h.open(r, prefixes, segs, trailing)
	h.Mu.RUnlock()
	switch {
	case err != nil:
		h.Logger.Error("view lookup failed", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	case redirect.code != 0:
		// Page layouts change on overwrite; never let a redirect be cached.
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Location", redirect.to)
		w.WriteHeader(redirect.code)
		return
	case f == nil:
		h.notFound(w)
		return
	}
	defer f.file.Close()
	hd := w.Header()
	hd.Set("Content-Type", contentType(f.asset))
	hd.Set("Cache-Control", "no-cache")
	hd.Set("ETag", etag(page.Revision, f.asset))
	// Zero modtime: no Last-Modified, conditional requests use only the ETag.
	http.ServeContent(w, r, "", time.Time{}, f.file)
}

func etag(rev int64, asset string) string {
	sum := sha1.Sum([]byte(asset))
	return fmt.Sprintf(`"%d-%x"`, rev, sum[:8])
}

// splitPath splits an escaped URL path into decoded segments. Encoded
// slashes, backslashes, NUL, empty and dot segments are refused outright;
// each segment is decoded exactly once.
func splitPath(esc string) (segs []string, trailing bool, ok bool) {
	lower := strings.ToLower(esc)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") || strings.Contains(lower, "%00") || strings.Contains(esc, "\\") {
		return nil, false, false
	}
	raw := strings.Split(strings.TrimPrefix(esc, "/"), "/")
	if raw[len(raw)-1] == "" {
		trailing = true
		raw = raw[:len(raw)-1]
	}
	if len(raw) == 0 {
		return nil, false, false
	}
	for _, s := range raw {
		d, err := url.PathUnescape(s)
		if err != nil || d == "" || d == "." || d == ".." {
			return nil, false, false
		}
		segs = append(segs, d)
	}
	return segs, trailing, true
}

type opened struct {
	file  *os.File
	asset string
}

type redirect struct {
	code int
	to   string
}

// open resolves the request under the shared content lock: page lookup,
// asset resolution and file open. The returned file stays readable after the
// lock is released even if the page is replaced.
func (h *handler) open(r *http.Request, prefixes, segs []string, trailing bool) (*opened, store.PageRef, redirect, error) {
	page, found, err := h.DB.LongestPage(r.Context(), prefixes)
	if err != nil || !found {
		return nil, page, redirect{}, err
	}
	pageSegs := strings.Count(page.Path, "/") + 1
	rest := segs[pageSegs:]
	base := "/" + page.Path + "/"
	var asset string
	switch {
	case len(rest) == 0 && !trailing:
		return nil, page, redirect{http.StatusPermanentRedirect, withQuery(base, r)}, nil
	case len(rest) == 0:
		if page.Entry != "index.html" {
			return nil, page, redirect{http.StatusFound, base + escapeSegments(page.Entry)}, nil
		}
		asset = "index.html"
	case trailing:
		asset = strings.Join(rest, "/") + "/index.html"
	default:
		asset = strings.Join(rest, "/")
	}
	clean, err := content.CleanAssetPath(asset)
	if err != nil {
		return nil, page, redirect{}, nil
	}
	root, err := os.OpenRoot(filepath.Join(h.SitesDir, filepath.FromSlash(page.Path)))
	if err != nil {
		return nil, page, redirect{}, nil
	}
	defer root.Close()
	f, err := root.Open(clean)
	if err != nil {
		return nil, page, redirect{}, nil
	}
	st, err := f.Stat()
	if err != nil || (!st.Mode().IsRegular() && !st.IsDir()) {
		f.Close()
		return nil, page, redirect{}, nil
	}
	if st.IsDir() {
		f.Close()
		// A directory without the trailing slash: redirect only if it has an index.
		if ist, err := root.Stat(clean + "/index.html"); err == nil && ist.Mode().IsRegular() && !trailing {
			return nil, page, redirect{http.StatusPermanentRedirect, withQuery(base+escapeSegments(clean)+"/", r)}, nil
		}
		return nil, page, redirect{}, nil
	}
	return &opened{file: f, asset: clean}, page, redirect{}, nil
}

func withQuery(p string, r *http.Request) string {
	if r.URL.RawQuery != "" {
		return p + "?" + r.URL.RawQuery
	}
	return p
}

// escapeSegments URL-encodes each segment, so redirects stay same-origin
// relative paths (never "//host").
func escapeSegments(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

var knownTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".htm": "text/html; charset=utf-8",
	".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".json": "application/json", ".txt": "text/plain; charset=utf-8", ".csv": "text/csv; charset=utf-8",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".ico": "image/x-icon", ".pdf": "application/pdf",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf",
	".mp4": "video/mp4", ".webm": "video/webm", ".mp3": "audio/mpeg", ".wasm": "application/wasm",
	".xml": "application/xml", ".map": "application/json", ".md": "text/markdown; charset=utf-8",
}

// contentType is chosen by the server from the extension; content never
// picks its own type, and unknown types are octet-stream.
func contentType(asset string) string {
	ext := strings.ToLower(path.Ext(asset))
	if t, ok := knownTypes[ext]; ok {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

var pages = template.Must(template.New("home").Parse(`<!DOCTYPE html>
<html lang="zh-Hant"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>pagehub</title>
<style>
body{margin:0;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang TC","Microsoft JhengHei",sans-serif;background:#f6f7f9;color:#1f2328;display:flex;min-height:100vh;align-items:center;justify-content:center}
main{background:#fff;border:1px solid #e3e6ea;border-radius:12px;padding:40px 48px;max-width:460px;text-align:center;box-shadow:0 1px 3px rgba(0,0,0,.04)}
h1{font-size:22px;margin:0 0 12px}p{color:#57606a;line-height:1.7;margin:0 0 20px}
a{display:inline-block;background:#1f6feb;color:#fff;text-decoration:none;padding:10px 18px;border-radius:8px;font-weight:600}
a.plain{background:none;color:#1f6feb;padding:0}
</style></head><body><main>{{if .NotFound}}
<h1>找不到這個頁面</h1><p>網址可能打錯，或頁面已被刪除。</p><a class="plain" href="/">回首頁</a>
{{else}}
<h1>pagehub</h1><p>公司內網的頁面發佈服務。頁面不公開列出，請向發佈者索取網址。</p>
{{if .AdminURL}}<a href="{{.AdminURL}}">我要發佈頁面 →</a>{{end}}
{{end}}</main></body></html>
`))

func (h *handler) home(w http.ResponseWriter) {
	admin := ""
	if h.AdminURL != nil {
		admin = h.AdminURL()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	pages.Execute(w, map[string]any{"AdminURL": admin})
}

func (h *handler) notFound(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusNotFound)
	pages.Execute(w, map[string]any{"NotFound": true})
}
