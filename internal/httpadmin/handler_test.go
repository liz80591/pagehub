package httpadmin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"pagehub/internal/auth"
	"pagehub/internal/domain"
	"pagehub/internal/service"
	"pagehub/internal/storage"
	"pagehub/internal/store"
)

const (
	adminHost  = "10.0.0.8:8766"
	adminOrig  = "http://10.0.0.8:8766"
	viewOrigin = "http://10.0.0.8:8765"
)

var bg = context.Background()

func init() { auth.Cost = 4 }

type tenv struct {
	t   *testing.T
	dir string
	db  *store.DB
	svc *service.Service
	h   http.Handler
}

func newTEnv(t *testing.T) *tenv {
	t.Helper()
	dir := t.TempDir()
	if err := storage.InitLayout(dir); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "pagehub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Migrate(bg); err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := service.New(service.Config{DB: db, DataDir: dir, Mu: &sync.RWMutex{}, Logger: quiet,
		ViewURL: func(p string) string { return viewOrigin + "/" + p + "/" }})
	h := New(Deps{Svc: svc, Logger: quiet, Version: "test",
		AllowedHost: func(h string) bool { return h == "10.0.0.8" || h == "127.0.0.1" || h == "localhost" },
		AdminURL:    func() string { return adminOrig + "/" }, ViewURL: func() string { return viewOrigin + "/" }})
	return &tenv{t: t, dir: dir, db: db, svc: svc, h: h}
}

// user creates an account that has already set its password.
func (e *tenv) user(name string, role domain.Role) service.Account {
	e.t.Helper()
	acc, err := e.svc.BootstrapAdmin(bg, name, name+"-顯示", "password-"+name)
	if err != nil {
		e.t.Fatal(err)
	}
	if role == domain.RoleUser {
		e.db.Exec(`UPDATE users SET role = 'user' WHERE id = ?`, acc.ID)
		acc.Role = domain.RoleUser
	}
	return acc
}

type client struct {
	e       *tenv
	cookies map[string]*http.Cookie
	extra   []*http.Cookie // sent in addition (e.g. a tossed cookie)
}

func (e *tenv) client() *client { return &client{e: e, cookies: map[string]*http.Cookie{}} }

func (c *client) do(req *http.Request) *httptest.ResponseRecorder {
	req.Host = adminHost
	for _, ck := range c.cookies {
		req.AddCookie(ck)
	}
	for _, ck := range c.extra {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	c.e.h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.MaxAge < 0 {
			delete(c.cookies, ck.Name)
		} else {
			c.cookies[ck.Name] = ck
		}
	}
	return rec
}

func (c *client) get(path string) *httptest.ResponseRecorder {
	return c.do(httptest.NewRequest("GET", "http://"+adminHost+path, nil))
}

// post sends a form. origin "" sends neither Origin nor Referer.
func (c *client) post(path string, form url.Values, origin string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "http://"+adminHost+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	return c.do(req)
}

var csrfRe = regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)

func csrfFrom(t *testing.T, body string) string {
	t.Helper()
	m := csrfRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no csrf token in page: %.300s", body)
	}
	return m[1]
}

// login logs in and returns the client and its CSRF token.
func (e *tenv) login(username, password string) (*client, string) {
	e.t.Helper()
	c := e.client()
	page := c.get("/login")
	rec := c.post("/login", url.Values{"username": {username}, "password": {password}, "csrf_token": {csrfFrom(e.t, page.Body.String())}}, adminOrig)
	if rec.Code != http.StatusSeeOther {
		e.t.Fatalf("login %s: %d %s", username, rec.Code, rec.Body.String())
	}
	home := c.get(rec.Header().Get("Location"))
	if home.Code != 200 {
		e.t.Fatalf("after login: %d", home.Code)
	}
	return c, csrfFrom(e.t, home.Body.String())
}

func TestLoginFlowAndSessionCookie(t *testing.T) {
	e := newTEnv(t)
	e.user("wang", domain.RoleUser)
	e.user("boss", domain.RoleAdmin)
	c := e.client()
	page := c.get("/login")
	if page.Code != 200 || !strings.Contains(page.Body.String(), "boss-顯示") || strings.Contains(page.Body.String(), "wang-顯示") {
		t.Fatalf("login page should list admins: %d", page.Code)
	}
	csrf := csrfFrom(t, page.Body.String())
	bad := c.post("/login", url.Values{"username": {"wang"}, "password": {"nope"}, "csrf_token": {csrf}}, adminOrig)
	if bad.Code != 401 || !strings.Contains(bad.Body.String(), "帳號或密碼不正確") {
		t.Fatalf("bad password: %d", bad.Code)
	}
	csrf = csrfFrom(t, bad.Body.String())
	for name, origin := range map[string]string{"no origin": "", "view port origin": viewOrigin, "other site": "http://evil.example"} {
		if rec := c.post("/login", url.Values{"username": {"wang"}, "password": {"password-wang"}, "csrf_token": {csrf}}, origin); rec.Code != 403 {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	page = c.get("/login")
	ok := c.post("/login", url.Values{"username": {"wang"}, "password": {"password-wang"}, "csrf_token": {csrfFrom(t, page.Body.String())}}, adminOrig)
	if ok.Code != 303 || ok.Header().Get("Location") != "/" {
		t.Fatalf("login: %d %v", ok.Code, ok.Header())
	}
	sc := c.cookies[sessionCookie]
	if sc == nil || !sc.HttpOnly || sc.SameSite != http.SameSiteLaxMode || sc.Path != "/" || sc.Domain != "" {
		t.Fatalf("session cookie = %+v", sc)
	}
	if home := c.get("/"); home.Code != 200 || !strings.Contains(home.Body.String(), "wang-顯示") {
		t.Fatalf("home must show the logged-in name: %d", home.Code)
	}
}

func TestLoginCSRFRequired(t *testing.T) {
	e := newTEnv(t)
	e.user("wang", domain.RoleUser)
	c := e.client()
	c.get("/login")
	if rec := c.post("/login", url.Values{"username": {"wang"}, "password": {"password-wang"}, "csrf_token": {"forged"}}, adminOrig); rec.Code != 403 {
		t.Fatalf("forged login csrf: %d", rec.Code)
	}
}

func TestAnonymousIsRedirectedAndNoListing(t *testing.T) {
	e := newTEnv(t)
	c := e.client()
	for _, p := range []string{"/", "/password"} {
		if rec := c.get(p); rec.Code != 303 || rec.Header().Get("Location") != "/login" {
			t.Errorf("GET %s anonymous: %d %q", p, rec.Code, rec.Header().Get("Location"))
		}
	}
	if rec := c.post("/pages/1/delete", url.Values{}, adminOrig); rec.Code != 303 {
		t.Errorf("anonymous delete: %d", rec.Code)
	}
}

func TestForcedPasswordChange(t *testing.T) {
	e := newTEnv(t)
	admin := e.user("boss", domain.RoleAdmin)
	acc, pw, err := e.svc.CreateUser(bg, domain.Actor{UserID: admin.ID, Role: domain.RoleAdmin, Source: domain.SourceWeb}, "mei", "小美", domain.RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	c := e.client()
	page := c.get("/login")
	rec := c.post("/login", url.Values{"username": {"mei"}, "password": {pw}, "csrf_token": {csrfFrom(t, page.Body.String())}}, adminOrig)
	if rec.Header().Get("Location") != "/password" {
		t.Fatalf("must-change login went to %q", rec.Header().Get("Location"))
	}
	if r := c.get("/"); r.Code != 303 || r.Header().Get("Location") != "/password" {
		t.Fatalf("home before change: %d %q", r.Code, r.Header().Get("Location"))
	}
	pp := c.get("/password")
	if pp.Code != 200 || strings.Contains(pp.Body.String(), `name="old_password"`) {
		t.Fatalf("forced change page: %d", pp.Code)
	}
	csrf := csrfFrom(t, pp.Body.String())
	oldSession := c.cookies[sessionCookie].Value
	if r := c.post("/password", url.Values{"new_password": {"brand-new-pw"}, "confirm_password": {"different"}, "csrf_token": {csrf}}, adminOrig); r.Code != 400 {
		t.Fatalf("mismatch: %d", r.Code)
	}
	if r := c.post("/password", url.Values{"new_password": {"brand-new-pw"}, "confirm_password": {"brand-new-pw"}, "csrf_token": {csrf}}, adminOrig); r.Code != 303 {
		t.Fatalf("change: %d %s", r.Code, r.Body.String())
	}
	if c.cookies[sessionCookie].Value == oldSession {
		t.Fatal("session not rotated after password change")
	}
	if _, _, ok, _ := e.svc.SessionUser(bg, oldSession); ok {
		t.Fatal("old session still valid")
	}
	if r := c.get("/"); r.Code != 200 {
		t.Fatalf("home after change: %d", r.Code)
	}
	_ = acc
}

// A published page on the view port (same host, other port) is same-site;
// cookies ride along, so Origin + CSRF must stop it.
func TestCrossPortAttackCannotMutate(t *testing.T) {
	e := newTEnv(t)
	wang := e.user("wang", domain.RoleUser)
	r, err := e.svc.PublishDirect(bg, domain.Actor{UserID: wang.ID, Role: domain.RoleUser, Source: domain.SourceAPI},
		service.Source{Name: "a.html", File: strings.NewReader("<title>A</title>"), Size: 16}, service.PublishCommand{Path: "victim"})
	if err != nil {
		t.Fatal(err)
	}
	c, csrf := e.login("wang", "password-wang")
	var id int64
	e.db.QueryRow(`SELECT id FROM nodes WHERE path='victim'`).Scan(&id)
	del := fmt.Sprintf("/pages/%d/delete", id)
	attempts := map[string]func() *httptest.ResponseRecorder{
		"view origin with csrf": func() *httptest.ResponseRecorder {
			return c.post(del, url.Values{"csrf_token": {csrf}}, viewOrigin)
		},
		"no origin, no referer": func() *httptest.ResponseRecorder { return c.post(del, url.Values{"csrf_token": {csrf}}, "") },
		"referer from view port": func() *httptest.ResponseRecorder {
			req := httptest.NewRequest("POST", "http://"+adminHost+del, strings.NewReader("csrf_token="+csrf))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Referer", viewOrigin+"/evil/")
			return c.do(req)
		},
		"right origin, no csrf": func() *httptest.ResponseRecorder { return c.post(del, url.Values{}, adminOrig) },
		"right origin, wrong csrf": func() *httptest.ResponseRecorder {
			return c.post(del, url.Values{"csrf_token": {"x" + csrf}}, adminOrig)
		},
		"bearer instead of csrf": func() *httptest.ResponseRecorder {
			tok, _, _ := e.svc.CreateToken(bg, domain.Actor{UserID: wang.ID, Role: domain.RoleUser, Source: domain.SourceWeb}, "t")
			req := httptest.NewRequest("POST", "http://"+adminHost+del, strings.NewReader(""))
			req.Header.Set("Origin", adminOrig)
			req.Header.Set("Authorization", "Bearer "+tok)
			return c.do(req)
		},
	}
	for name, try := range attempts {
		if rec := try(); rec.Code != 403 {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	if n := countRows(t, e, `SELECT count(*) FROM nodes WHERE path='victim'`); n != 1 {
		t.Fatal("page deleted by a forged request")
	}
	// The legitimate form works, also with the header token.
	req := httptest.NewRequest("POST", "http://"+adminHost+del, strings.NewReader(fmt.Sprintf("expected_revision=%d", r.Revision)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", adminOrig)
	req.Header.Set("X-CSRF-Token", csrf)
	if rec := c.do(req); rec.Code != 303 || !strings.Contains(rec.Header().Get("Location"), "m=deleted") {
		t.Fatalf("legit delete: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func countRows(t *testing.T, e *tenv, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDuplicateSessionCookieForcesRelogin(t *testing.T) {
	e := newTEnv(t)
	e.user("wang", domain.RoleUser)
	c, _ := e.login("wang", "password-wang")
	real := c.cookies[sessionCookie].Value
	c.extra = []*http.Cookie{{Name: sessionCookie, Value: "tossed-by-a-page"}}
	rec := c.get("/")
	if rec.Code != 303 || rec.Header().Get("Location") != "/login?m=reauth" {
		t.Fatalf("dup cookie: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if _, _, ok, _ := e.svc.SessionUser(bg, real); ok {
		t.Fatal("session kept despite duplicate cookies")
	}
}

func TestLoginNeverReusesIncomingSession(t *testing.T) {
	e := newTEnv(t)
	e.user("wang", domain.RoleUser)
	e.user("evil", domain.RoleUser)
	attacker, _ := e.login("evil", "password-evil")
	planted := attacker.cookies[sessionCookie].Value
	victim := e.client()
	victim.cookies[sessionCookie] = &http.Cookie{Name: sessionCookie, Value: planted}
	page := victim.get("/login")
	if page.Code != 303 { // already "logged in" as evil: shows that name, user can log out
		t.Logf("login page with planted session: %d", page.Code)
	}
	victim2 := e.client()
	victim2.cookies[sessionCookie] = &http.Cookie{Name: sessionCookie, Value: planted}
	victim2.cookies[loginCSRFCookie] = &http.Cookie{Name: loginCSRFCookie, Value: "lc"}
	rec := victim2.post("/login", url.Values{"username": {"wang"}, "password": {"password-wang"}, "csrf_token": {"lc"}}, adminOrig)
	if rec.Code != 303 || victim2.cookies[sessionCookie].Value == planted {
		t.Fatalf("login reused the incoming session: %d", rec.Code)
	}
	if _, _, ok, _ := e.svc.SessionUser(bg, planted); ok {
		t.Fatal("planted session survived the victim's login")
	}
}

func TestHostCheckAndSecurityHeaders(t *testing.T) {
	e := newTEnv(t)
	req := httptest.NewRequest("GET", "http://evil.example/login", nil)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMisdirectedRequest {
		t.Fatalf("unknown host: %d", rec.Code)
	}
	rec = e.client().get("/login")
	h := rec.Header()
	if h.Get("X-Frame-Options") != "DENY" || h.Get("Cache-Control") != "no-store" || !strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors 'none'") || h.Get("Referrer-Policy") != "same-origin" || strings.Contains(h.Get("Content-Security-Policy"), "script-src") {
		t.Fatalf("headers: %v", h)
	}
	if strings.Contains(rec.Body.String(), "onclick") || strings.Contains(rec.Body.String(), "<script>") {
		t.Fatal("inline script in admin page (CSP forbids it)")
	}
}

type apiClient struct {
	e     *tenv
	token string
}

func (a apiClient) req(method, path string, body io.Reader, ctype string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://"+adminHost+path, body)
	req.Host = adminHost
	if a.token != "" {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	rec := httptest.NewRecorder()
	a.e.h.ServeHTTP(rec, req)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		a.e.t.Fatalf("CORS header on %s", path)
	}
	return rec
}

func (e *tenv) api(acc service.Account) apiClient {
	tok, _, err := e.svc.CreateToken(bg, domain.Actor{UserID: acc.ID, Role: acc.Role, Source: domain.SourceWeb}, "test")
	if err != nil {
		e.t.Fatal(err)
	}
	return apiClient{e: e, token: tok}
}

type mpPart struct{ field, filename, body string }

func multipartForm(t *testing.T, parts ...mpPart) (io.Reader, string) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for _, p := range parts {
		if p.filename == "" {
			w.WriteField(p.field, p.body)
			continue
		}
		h := make(map[string][]string)
		h["Content-Disposition"] = []string{fmt.Sprintf(`form-data; name=%q; filename=%q`, p.field, p.filename)}
		h["Content-Type"] = []string{"application/octet-stream"}
		pw, err := w.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		pw.Write([]byte(p.body))
	}
	w.Close()
	return &b, w.FormDataContentType()
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("not JSON (%d): %s", rec.Code, rec.Body.String())
	}
	return m
}

func TestAPIIsBearerOnly(t *testing.T) {
	e := newTEnv(t)
	wang := e.user("wang", domain.RoleUser)
	c, _ := e.login("wang", "password-wang")
	// A browser session cookie is not an API credential.
	req := httptest.NewRequest("GET", "http://"+adminHost+"/api/v1/whoami", nil)
	if rec := c.do(req); rec.Code != 401 || decode(t, rec)["error"] != "unauthorized" {
		t.Fatalf("cookie on API: %d", rec.Code)
	}
	a := e.api(wang)
	rec := a.req("GET", "/api/v1/whoami", nil, "")
	m := decode(t, rec)
	if rec.Code != 200 || m["username"] != "wang" || m["display_name"] != "wang-顯示" || m["role"] != "user" || m["id"] == nil {
		t.Fatalf("whoami: %d %v", rec.Code, m)
	}
	if _, leaked := m["password_hash"]; leaked {
		t.Fatal("hash leaked")
	}
	if rec := a.req("OPTIONS", "/api/v1/publish", nil, ""); rec.Code != 405 {
		t.Fatalf("OPTIONS: %d", rec.Code)
	}
	if rec := (apiClient{e: e, token: "ph_nope"}).req("GET", "/api/v1/whoami", nil, ""); rec.Code != 401 {
		t.Fatalf("bad token: %d", rec.Code)
	}
	e.db.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, wang.ID)
	if rec := a.req("GET", "/api/v1/whoami", nil, ""); rec.Code != 401 {
		t.Fatalf("disabled user token: %d", rec.Code)
	}
}

func TestAPIPublishFlow(t *testing.T) {
	e := newTEnv(t)
	wang := e.user("wang", domain.RoleUser)
	lee := e.user("lee", domain.RoleUser)
	a := e.api(wang)
	pub := func(parts ...mpPart) (*httptest.ResponseRecorder, map[string]any) {
		body, ct := multipartForm(t, parts...)
		rec := a.req("POST", "/api/v1/publish", body, ct)
		return rec, decode(t, rec)
	}
	rec, m := pub(mpPart{"path", "", "em/q4"}, mpPart{"file", "report.html", "<title>Q4 分析</title>"})
	if rec.Code != 201 || m["result"] != "created" || m["url"] != viewOrigin+"/em/q4/" || m["title"] != "Q4 分析" {
		t.Fatalf("create: %d %v", rec.Code, m)
	}
	rec, m = pub(mpPart{"path", "", "em/q4"}, mpPart{"file", "report.html", "v2"})
	if rec.Code != 409 || m["error"] != "overwrite_required" || m["status"] != "mine" || m["request_id"] == "" {
		t.Fatalf("no overwrite: %d %v", rec.Code, m)
	}
	rec, m = pub(mpPart{"path", "", "em/q4"}, mpPart{"overwrite", "", "true"}, mpPart{"file", "report.html", "v2"})
	if rec.Code != 200 || m["result"] != "overwritten" {
		t.Fatalf("overwrite: %d %v", rec.Code, m)
	}
	// Multi-file with relative names: directories are kept (no basename).
	rec, m = pub(mpPart{"path", "", "site"}, mpPart{"files", "index.html", "<title>S</title>"}, mpPart{"files", "detail/sales.html", "sales"})
	if rec.Code != 201 {
		t.Fatalf("multi: %d %v", rec.Code, m)
	}
	if b := readSite(t, e, "site/detail/sales.html"); b != "sales" {
		t.Fatalf("relative path lost: %q", b)
	}
	rec, m = pub(mpPart{"path", "", "multi"}, mpPart{"files", "a.html", "<title>A</title>"}, mpPart{"files", "b.html", "<title>B</title>"})
	if rec.Code != 422 || m["error"] != "entry_required" || len(m["candidates"].([]any)) != 2 {
		t.Fatalf("entry_required: %d %v", rec.Code, m)
	}
	rec, m = pub(mpPart{"path", "", "multi"}, mpPart{"entry", "", "b.html"}, mpPart{"files", "a.html", "<title>A</title>"}, mpPart{"files", "b.html", "<title>B</title>"})
	if rec.Code != 201 || m["entry"] != "b.html" {
		t.Fatalf("with entry: %d %v", rec.Code, m)
	}
	for name, parts := range map[string][]mpPart{
		"unknown field":   {{"path", "", "x"}, {"color", "", "red"}, {"file", "a.html", "x"}},
		"duplicate field": {{"path", "", "x"}, {"path", "", "y"}, {"file", "a.html", "x"}},
		"file and files":  {{"path", "", "x"}, {"file", "a.html", "x"}, {"files", "b.html", "y"}},
		"two file parts":  {{"path", "", "x"}, {"file", "a.html", "x"}, {"file", "b.html", "y"}},
		"bad overwrite":   {{"path", "", "x"}, {"overwrite", "", "yes"}, {"file", "a.html", "x"}},
		"no file":         {{"path", "", "x"}},
	} {
		if rec, m := pub(parts...); rec.Code != 400 || m["error"] != "invalid_request" {
			t.Errorf("%s: %d %v", name, rec.Code, m)
		}
	}
	if rec, m := pub(mpPart{"path", "", "Bad Path"}, mpPart{"file", "a.html", "x"}); rec.Code != 400 || m["error"] != "invalid_path" {
		t.Errorf("invalid path: %d %v", rec.Code, m)
	}
	lp := e.api(lee)
	body, ct := multipartForm(t, mpPart{"path", "", "em/q4"}, mpPart{"overwrite", "", "true"}, mpPart{"file", "a.html", "x"})
	if rec := lp.req("POST", "/api/v1/publish", body, ct); rec.Code != 409 || decode(t, rec)["error"] != "path_conflict" {
		t.Errorf("other's page: %d", rec.Code)
	}
}

func readSite(t *testing.T, e *tenv, p string) string {
	t.Helper()
	b, err := readFile(filepath.Join(e.dir, "sites", filepath.FromSlash(p)))
	if err != nil {
		return "<missing>"
	}
	return b
}

func TestAPIUploadTooLarge(t *testing.T) {
	e := newTEnv(t)
	wang := e.user("wang", domain.RoleUser)
	a := e.api(wang)
	big := strings.Repeat("x", int(e.svc.Limits().RawBytes)+10)
	body, ct := multipartForm(t, mpPart{"path", "", "big"}, mpPart{"file", "a.html", big})
	rec := a.req("POST", "/api/v1/publish", body, ct)
	if rec.Code != 413 || decode(t, rec)["error"] != "upload_too_large" {
		t.Fatalf("too large: %d %s", rec.Code, rec.Body.String()[:min(200, rec.Body.Len())])
	}
}

func TestAPICheckAndPages(t *testing.T) {
	e := newTEnv(t)
	wang := e.user("wang", domain.RoleUser)
	a := e.api(wang)
	for _, p := range []string{"a", "b", "c"} {
		body, ct := multipartForm(t, mpPart{"path", "", p}, mpPart{"file", "x.html", "<title>" + p + "</title>"})
		if rec := a.req("POST", "/api/v1/publish", body, ct); rec.Code != 201 {
			t.Fatal(rec.Body.String())
		}
	}
	rec := a.req("GET", "/api/v1/check?path=a", nil, "")
	if m := decode(t, rec); rec.Code != 200 || m["status"] != "mine" || m["revision"] == nil {
		t.Fatalf("check: %v", m)
	}
	rec = a.req("GET", "/api/v1/check?path=Bad!", nil, "")
	if m := decode(t, rec); rec.Code != 200 || m["status"] != "invalid" {
		t.Fatalf("check invalid: %d %v", rec.Code, m)
	}
	rec = a.req("GET", "/api/v1/pages?limit=2", nil, "")
	m := decode(t, rec)
	if len(m["pages"].([]any)) != 2 || m["next_after_id"] == nil {
		t.Fatalf("pages: %v", m)
	}
	rec = a.req("GET", fmt.Sprintf("/api/v1/pages?limit=2&after_id=%v", m["next_after_id"]), nil, "")
	m = decode(t, rec)
	if len(m["pages"].([]any)) != 1 || m["next_after_id"] != nil {
		t.Fatalf("pages 2: %v", m)
	}
	if rec := a.req("GET", "/api/v1/pages?limit=999", nil, ""); rec.Code != 400 {
		t.Fatalf("limit cap: %d", rec.Code)
	}
}

func TestWebDeletePermissions(t *testing.T) {
	e := newTEnv(t)
	wang := e.user("wang", domain.RoleUser)
	e.user("lee", domain.RoleUser)
	e.user("boss", domain.RoleAdmin)
	publish := func(path string) int64 {
		_, err := e.svc.PublishDirect(bg, domain.Actor{UserID: wang.ID, Role: domain.RoleUser, Source: domain.SourceAPI},
			service.Source{Name: "a.html", File: strings.NewReader("x"), Size: 1}, service.PublishCommand{Path: path})
		if err != nil {
			t.Fatal(err)
		}
		var id int64
		e.db.QueryRow(`SELECT id FROM nodes WHERE path = ?`, path).Scan(&id)
		return id
	}
	p1, p2 := publish("p1"), publish("p2")
	rev := func(id int64) string {
		return fmt.Sprint(countRows(t, e, `SELECT revision FROM page_details WHERE node_id = ?`, id))
	}
	lee, leeCSRF := e.login("lee", "password-lee")
	if rec := lee.post(fmt.Sprintf("/pages/%d/delete", p1), url.Values{"csrf_token": {leeCSRF}, "expected_revision": {rev(p1)}}, adminOrig); !strings.Contains(rec.Header().Get("Location"), "e=forbidden") {
		t.Fatalf("other user delete: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	boss, bossCSRF := e.login("boss", "password-boss")
	if rec := boss.post(fmt.Sprintf("/pages/%d/delete", p1), url.Values{"csrf_token": {bossCSRF}, "expected_revision": {rev(p1)}}, adminOrig); !strings.Contains(rec.Header().Get("Location"), "m=deleted") {
		t.Fatalf("admin delete: %q", rec.Header().Get("Location"))
	}
	w, wCSRF := e.login("wang", "password-wang")
	if rec := w.post(fmt.Sprintf("/pages/%d/delete", p2), url.Values{"csrf_token": {wCSRF}, "expected_revision": {"1"}}, adminOrig); !strings.Contains(rec.Header().Get("Location"), "e=revision_conflict") {
		t.Fatalf("stale revision: %q", rec.Header().Get("Location"))
	}
	// Disabling an account kills its live session.
	e.db.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, wang.ID)
	if rec := w.get("/"); rec.Code != 303 {
		t.Fatalf("disabled user's session: %d", rec.Code)
	}
}

func TestLogout(t *testing.T) {
	e := newTEnv(t)
	e.user("wang", domain.RoleUser)
	c, csrf := e.login("wang", "password-wang")
	token := c.cookies[sessionCookie].Value
	if rec := c.post("/logout", url.Values{"csrf_token": {csrf}}, adminOrig); rec.Code != 303 {
		t.Fatalf("logout: %d", rec.Code)
	}
	if _, _, ok, _ := e.svc.SessionUser(bg, token); ok {
		t.Fatal("session survived logout")
	}
}

var _ = time.Second

func readFile(p string) (string, error) {
	b, err := os.ReadFile(p)
	return string(b), err
}

// Codex M2 P1: ordinary web forms must not accept multipart bodies (Go
// would spool them to the OS temp dir with no limit) or large bodies.
func TestFormsRejectMultipartAndLargeBodies(t *testing.T) {
	e := newTEnv(t)
	e.user("wang", domain.RoleUser)
	c, csrf := e.login("wang", "password-wang")
	body, ct := multipartForm(t, mpPart{"csrf_token", "", csrf}, mpPart{"new_password", "", "x"}, mpPart{"blob", "big.bin", strings.Repeat("x", 1<<20)})
	req := httptest.NewRequest("POST", "http://"+adminHost+"/password", body)
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Origin", adminOrig)
	if rec := c.do(req); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("multipart form: %d", rec.Code)
	}
	big := url.Values{"csrf_token": {csrf}, "pad": {strings.Repeat("x", 100<<10)}}
	if rec := c.post("/password", big, adminOrig); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("large form: %d", rec.Code)
	}
	lc := e.client()
	lc.get("/login")
	req = httptest.NewRequest("POST", "http://"+adminHost+"/login", strings.NewReader("x"))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=zz")
	req.Header.Set("Origin", adminOrig)
	if rec := lc.do(req); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("multipart login: %d", rec.Code)
	}
}

// Codex M2 P2: refuse a part beyond the file-count limit before spooling it.
func TestAPIMultipartFileCountLimit(t *testing.T) {
	e := newTEnv(t)
	wang := e.user("wang", domain.RoleUser)
	a := e.api(wang)
	parts := []mpPart{{"path", "", "many"}}
	for i := 0; i <= e.svc.Limits().Files; i++ {
		parts = append(parts, mpPart{"files", fmt.Sprintf("f%d.html", i), ""})
	}
	body, ct := multipartForm(t, parts...)
	rec := a.req("POST", "/api/v1/publish", body, ct)
	if rec.Code != 413 || decode(t, rec)["error"] != "upload_too_large" {
		t.Fatalf("too many files: %d %s", rec.Code, rec.Body.String())
	}
	ents, _ := os.ReadDir(filepath.Join(e.dir, "tmp"))
	if len(ents) != 0 {
		t.Fatalf("spool left behind: %d entries", len(ents))
	}
}

// Codex M2 P2: a narrower-path tossed cookie must be cleared too, or the
// user is logged out again every time they open that path.
func TestDuplicateCookieClearedAtRequestPath(t *testing.T) {
	e := newTEnv(t)
	e.user("wang", domain.RoleUser)
	c, _ := e.login("wang", "password-wang")
	c.extra = []*http.Cookie{{Name: sessionCookie, Value: "tossed"}}
	rec := c.get("/password")
	var paths []string
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == sessionCookie && ck.MaxAge < 0 {
			paths = append(paths, ck.Path)
		}
	}
	if !slices.Contains(paths, "/") || !slices.Contains(paths, "/password") {
		t.Fatalf("cleared paths = %v", paths)
	}
}

// Codex M2 P2: the web delete form must carry a revision.
func TestWebDeleteRequiresRevision(t *testing.T) {
	e := newTEnv(t)
	wang := e.user("wang", domain.RoleUser)
	e.svc.PublishDirect(bg, domain.Actor{UserID: wang.ID, Role: domain.RoleUser, Source: domain.SourceAPI},
		service.Source{Name: "a.html", File: strings.NewReader("x"), Size: 1}, service.PublishCommand{Path: "p"})
	var id int64
	e.db.QueryRow(`SELECT id FROM nodes WHERE path='p'`).Scan(&id)
	c, csrf := e.login("wang", "password-wang")
	rec := c.post(fmt.Sprintf("/pages/%d/delete", id), url.Values{"csrf_token": {csrf}}, adminOrig)
	if !strings.Contains(rec.Header().Get("Location"), "e=invalid_request") {
		t.Fatalf("no revision: %q", rec.Header().Get("Location"))
	}
	if countRows(t, e, `SELECT count(*) FROM nodes WHERE path='p'`) != 1 {
		t.Fatal("deleted without a revision")
	}
}

// Codex M2 P2: sliding expiry must reach the browser cookie.
func TestSessionCookieRefreshedOnRenewal(t *testing.T) {
	e := newTEnv(t)
	e.user("wang", domain.RoleUser)
	now := time.Now()
	e.svc.SetNowForTest(func() time.Time { return now })
	c, _ := e.login("wang", "password-wang")
	now = now.Add(2 * time.Hour)
	rec := c.get("/")
	var got *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == sessionCookie {
			got = ck
		}
	}
	if got == nil || got.MaxAge <= 0 {
		t.Fatalf("cookie not refreshed: %+v", got)
	}
}

// Codex M2 P2: unauthenticated API callers are limited per IP, so rotating
// bogus tokens does not get a fresh allowance each time.
func TestAPIPreAuthRateLimit(t *testing.T) {
	e := newTEnv(t)
	limited := false
	for i := 0; i < 400; i++ {
		rec := (apiClient{e: e, token: fmt.Sprintf("ph_bogus%d", i)}).req("GET", "/api/v1/whoami", nil, "")
		if rec.Code == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("rotating bogus tokens never hit a limit")
	}
}
