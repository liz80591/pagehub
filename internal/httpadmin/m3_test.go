package httpadmin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"pagehub/internal/domain"
	"pagehub/internal/service"
)

func (c *client) postMultipart(path, csrf string, parts ...mpPart) *httptest.ResponseRecorder {
	body, ct := multipartForm(c.e.t, parts...)
	req := httptest.NewRequest("POST", "http://"+adminHost+path, body)
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Origin", adminOrig)
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	return c.do(req)
}

func jsonOf(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("not JSON (%d): %.300s", rec.Code, rec.Body.String())
	}
	return m
}

func (e *tenv) publishAs(acc service.Account, path, body string) int64 {
	e.t.Helper()
	_, err := e.svc.PublishDirect(bg, domain.Actor{UserID: acc.ID, Role: acc.Role, Source: domain.SourceAPI},
		service.Source{Name: "a.html", File: strings.NewReader(body), Size: int64(len(body))}, service.PublishCommand{Path: path})
	if err != nil {
		e.t.Fatal(err)
	}
	return int64(countRows(e.t, e, `SELECT id FROM nodes WHERE path = ?`, path))
}

func TestWebPublishFlow(t *testing.T) {
	e := newTEnv(t)
	e.user("wang", domain.RoleUser)
	c, csrf := e.login("wang", "password-wang")
	if rec := c.get("/publish"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `data-csrf="`+csrf+`"`) || !strings.Contains(rec.Body.String(), "/_static/publish.js") {
		t.Fatalf("publish page: %d", rec.Code)
	}
	// The upload endpoint takes its CSRF token from the header only.
	if rec := c.postMultipart("/uploads", "", mpPart{"csrf_token", "", csrf}, mpPart{"file", "q4.html", "<title>Q4</title>"}); rec.Code != 403 {
		t.Fatalf("upload without header token: %d", rec.Code)
	}
	rec := c.postMultipart("/uploads", csrf, mpPart{"file", "q4.html", "<title>Q4 報告</title>"})
	up := jsonOf(t, rec)
	if rec.Code != 201 || up["upload_id"] == "" || up["title"] != "Q4 報告" {
		t.Fatalf("upload: %d %v", rec.Code, up)
	}
	if m := jsonOf(t, c.get("/path-check?path=em/q4")); m["status"] != "free" {
		t.Fatalf("check: %v", m)
	}
	form := url.Values{"csrf_token": {csrf}, "upload_id": {up["upload_id"].(string)}, "path": {"em/q4"}}
	rec = c.post("/publish", form, adminOrig)
	m := jsonOf(t, rec)
	if rec.Code != 200 || m["redirect"] != "/publish/done?path=em%2Fq4" {
		t.Fatalf("publish: %d %v", rec.Code, m)
	}
	done := c.get(m["redirect"].(string))
	if done.Code != 200 || !strings.Contains(done.Body.String(), viewOrigin+"/em/q4/") || !strings.Contains(done.Body.String(), "Q4 報告") {
		t.Fatalf("done: %d", done.Code)
	}
	// Reusing a consumed upload is a JSON error, not a page.
	rec = c.post("/publish", form, adminOrig)
	if m := jsonOf(t, rec); rec.Code != 404 || m["error"] != "not_found" {
		t.Fatalf("reuse: %d %v", rec.Code, m)
	}
	// Folder tree and folder creation.
	if rec := c.post("/folders", url.Values{"csrf_token": {csrf}, "path": {"mkt/h2"}}, adminOrig); rec.Code != 201 {
		t.Fatalf("create folder: %d %s", rec.Code, rec.Body.String())
	}
	nodes := jsonOf(t, c.get("/folders"))["nodes"].([]any)
	var paths []string
	for _, n := range nodes {
		paths = append(paths, n.(map[string]any)["path"].(string))
	}
	if strings.Join(paths, ",") != "em,em/q4,mkt,mkt/h2" {
		t.Fatalf("tree = %v", paths)
	}
	if rec := c.post("/folders", url.Values{"csrf_token": {csrf}, "path": {"em/q4/sub"}}, adminOrig); rec.Code != 409 && rec.Code != 400 {
		t.Fatalf("folder under page: %d", rec.Code)
	}
}

func TestPublishPageLockedPathAndDone(t *testing.T) {
	e := newTEnv(t)
	wang := e.user("wang", domain.RoleUser)
	e.user("lee", domain.RoleUser)
	e.publishAs(wang, "em/q4", "<title>Q4</title>")
	c, _ := e.login("wang", "password-wang")
	if rec := c.get("/publish?path=em/q4"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `data-locked-path="em/q4"`) {
		t.Fatalf("owner update page: %d", rec.Code)
	}
	l, _ := e.login("lee", "password-lee")
	if rec := l.get("/publish?path=em/q4"); rec.Code != 404 {
		t.Fatalf("other's update page: %d", rec.Code)
	}
	if rec := l.get("/publish/done?path=em/q4"); rec.Code != 404 || strings.Contains(rec.Body.String(), "/em/q4/") {
		t.Fatalf("other's done page: %d", rec.Code)
	}
}

func TestAdminRoutesForbiddenForUsers(t *testing.T) {
	e := newTEnv(t)
	e.user("wang", domain.RoleUser)
	boss := e.user("boss", domain.RoleAdmin)
	c, csrf := e.login("wang", "password-wang")
	for _, p := range []string{"/admin/pages", "/admin/users", fmt.Sprintf("/admin/users/%d/transfer-pages", boss.ID)} {
		if rec := c.get(p); rec.Code != 403 {
			t.Errorf("GET %s as user: %d", p, rec.Code)
		}
	}
	posts := map[string]url.Values{
		"/admin/users": {"username": {"x"}, "display_name": {"x"}, "role": {"admin"}},
		fmt.Sprintf("/admin/users/%d/reset-password", boss.ID): {},
		fmt.Sprintf("/admin/users/%d/disable", boss.ID):        {},
	}
	for p, f := range posts {
		f.Set("csrf_token", csrf)
		if rec := c.post(p, f, adminOrig); rec.Code != 403 {
			t.Errorf("POST %s as user: %d", p, rec.Code)
		}
	}
	if n := countRows(t, e, `SELECT count(*) FROM users WHERE username = 'x'`); n != 0 {
		t.Fatal("user created by non-admin")
	}
	if home := c.get("/"); strings.Contains(home.Body.String(), "/admin/pages") {
		t.Fatal("admin nav shown to a user")
	}
}

var secretRe = regexp.MustCompile(`<div class="secret"><span>([^<]+)</span>`)

func TestAdminUserManagement(t *testing.T) {
	e := newTEnv(t)
	boss := e.user("boss", domain.RoleAdmin)
	c, csrf := e.login("boss", "password-boss")
	rec := c.post("/admin/users", url.Values{"csrf_token": {csrf}, "username": {"mei"}, "display_name": {"小美"}, "role": {"user"}}, adminOrig)
	rec = c.get(rec.Header().Get("Location"))
	m := secretRe.FindStringSubmatch(rec.Body.String())
	if rec.Code != 200 || m == nil {
		t.Fatalf("create: %d %.400s", rec.Code, rec.Body.String())
	}
	if again := c.get("/admin/users"); secretRe.MatchString(again.Body.String()) {
		t.Fatal("initial password shown again")
	}
	mc := e.client()
	page := mc.get("/login")
	if r := mc.post("/login", url.Values{"username": {"mei"}, "password": {m[1]}, "csrf_token": {csrfFrom(t, page.Body.String())}}, adminOrig); r.Header().Get("Location") != "/password" {
		t.Fatalf("new user login: %d %q", r.Code, r.Header().Get("Location"))
	}
	if rec := c.post("/admin/users", url.Values{"csrf_token": {csrf}, "username": {"mei"}, "display_name": {"x"}, "role": {"user"}}, adminOrig); rec.Code != 400 || !strings.Contains(rec.Body.String(), "已經存在") {
		t.Fatalf("duplicate: %d", rec.Code)
	}
	var meiID int64
	e.db.QueryRow(`SELECT id FROM users WHERE username='mei'`).Scan(&meiID)
	rec = c.post(fmt.Sprintf("/admin/users/%d/reset-password", meiID), url.Values{"csrf_token": {csrf}}, adminOrig)
	rec = c.get(rec.Header().Get("Location"))
	if rec.Code != 200 || !secretRe.MatchString(rec.Body.String()) || !strings.Contains(rec.Body.String(), "已重設 mei") {
		t.Fatalf("reset: %d", rec.Code)
	}
	if rec := c.post(fmt.Sprintf("/admin/users/%d/disable", meiID), url.Values{"csrf_token": {csrf}}, adminOrig); rec.Header().Get("Location") != "/admin/users?m=disabled" {
		t.Fatalf("disable: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := c.post(fmt.Sprintf("/admin/users/%d/disable", boss.ID), url.Values{"csrf_token": {csrf}}, adminOrig); rec.Code != 400 {
		t.Fatalf("disable self: %d", rec.Code)
	}
	if rec := c.post(fmt.Sprintf("/admin/users/%d/enable", meiID), url.Values{"csrf_token": {csrf}}, adminOrig); rec.Header().Get("Location") != "/admin/users?m=enabled" {
		t.Fatalf("enable: %q", rec.Header().Get("Location"))
	}
}

func TestAdminPagesFoldersAndTransfer(t *testing.T) {
	e := newTEnv(t)
	wang := e.user("wang", domain.RoleUser)
	lee := e.user("lee", domain.RoleUser)
	e.user("boss", domain.RoleAdmin)
	pid := e.publishAs(wang, "em/a", "<title>A 頁</title>")
	e.publishAs(wang, "em/b", "<title>B 頁</title>")
	e.svc.CreateFolder(bg, domain.Actor{UserID: wang.ID, Role: domain.RoleUser, Source: domain.SourceWeb}, "mkt")
	c, csrf := e.login("boss", "password-boss")
	all := c.get("/admin/pages")
	body := all.Body.String()
	if all.Code != 200 || !strings.Contains(body, "A 頁") || !strings.Contains(body, "資料夾 · 2 頁") || !strings.Contains(body, "2 個頁面") {
		t.Fatalf("all pages: %d", all.Code)
	}
	if empty := c.get("/admin/pages?filter=empty"); strings.Contains(empty.Body.String(), "A 頁") || !strings.Contains(empty.Body.String(), "mkt/") {
		t.Fatal("empty filter")
	}
	// Transfer one page.
	if rec := c.post(fmt.Sprintf("/admin/pages/%d/transfer", pid), url.Values{"csrf_token": {csrf}, "to_user_id": {fmt.Sprint(lee.ID)}}, adminOrig); rec.Header().Get("Location") != "/admin/pages?m=transferred" {
		t.Fatalf("transfer: %q", rec.Header().Get("Location"))
	}
	if owner := countRows(t, e, `SELECT owner_id FROM page_details WHERE node_id = ?`, pid); int64(owner) != lee.ID {
		t.Fatal("owner unchanged")
	}
	// Folder delete: preview lists pages; a stale fingerprint is refused.
	var em int64
	e.db.QueryRow(`SELECT id FROM nodes WHERE path='em'`).Scan(&em)
	pv := c.get(fmt.Sprintf("/admin/folders/%d/delete", em))
	fp := regexp.MustCompile(`name="fingerprint" value="([^"]+)"`).FindStringSubmatch(pv.Body.String())
	if pv.Code != 200 || fp == nil || !strings.Contains(pv.Body.String(), "B 頁") {
		t.Fatalf("preview: %d", pv.Code)
	}
	e.publishAs(wang, "em/c", "new")
	if rec := c.post(fmt.Sprintf("/admin/folders/%d/delete", em), url.Values{"csrf_token": {csrf}, "fingerprint": {fp[1]}}, adminOrig); rec.Code != 409 {
		t.Fatalf("stale fingerprint: %d", rec.Code)
	}
	pv = c.get(fmt.Sprintf("/admin/folders/%d/delete", em))
	fp = regexp.MustCompile(`name="fingerprint" value="([^"]+)"`).FindStringSubmatch(pv.Body.String())
	if rec := c.post(fmt.Sprintf("/admin/folders/%d/delete", em), url.Values{"csrf_token": {csrf}, "fingerprint": {fp[1]}}, adminOrig); rec.Header().Get("Location") != "/admin/pages?m=folder_deleted" {
		t.Fatalf("delete folder: %q", rec.Header().Get("Location"))
	}
	if n := countRows(t, e, `SELECT count(*) FROM nodes WHERE path LIKE 'em%'`); n != 0 {
		t.Fatalf("%d nodes left", n)
	}
	// Transfer all of a user's pages.
	e.publishAs(wang, "w1", "x")
	if rec := c.post(fmt.Sprintf("/admin/users/%d/transfer-pages", wang.ID), url.Values{"csrf_token": {csrf}, "to_user_id": {fmt.Sprint(lee.ID)}}, adminOrig); rec.Header().Get("Location") != "/admin/users?m=transferred" {
		t.Fatalf("transfer all: %q", rec.Header().Get("Location"))
	}
	if n := countRows(t, e, `SELECT count(*) FROM page_details WHERE owner_id = ?`, wang.ID); n != 0 {
		t.Fatalf("wang still owns %d", n)
	}
}

var _ = http.StatusOK

// Codex M3 P2: a web overwrite must carry the revision it was checked at.
func TestWebOverwriteRequiresRevision(t *testing.T) {
	e := newTEnv(t)
	wang := e.user("wang", domain.RoleUser)
	e.publishAs(wang, "p", "<title>v1</title>")
	c, csrf := e.login("wang", "password-wang")
	up := jsonOf(t, c.postMultipart("/uploads", csrf, mpPart{"file", "a.html", "v2"}))
	rec := c.post("/publish", url.Values{"csrf_token": {csrf}, "upload_id": {up["upload_id"].(string)}, "path": {"p"}, "overwrite": {"true"}}, adminOrig)
	if m := jsonOf(t, rec); rec.Code != 400 || m["error"] != "invalid_request" {
		t.Fatalf("overwrite without revision: %d %v", rec.Code, m)
	}
}

// Codex M3 P2: one-time secrets are delivered by POST/303/GET, shown once,
// so a refresh neither repeats the action nor shows the secret again.
func TestOneTimeSecretsUsePostRedirectGet(t *testing.T) {
	e := newTEnv(t)
	e.user("boss", domain.RoleAdmin)
	c, csrf := e.login("boss", "password-boss")
	rec := c.post("/admin/users", url.Values{"csrf_token": {csrf}, "username": {"mei"}, "display_name": {"小美"}, "role": {"user"}}, adminOrig)
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/users" {
		t.Fatalf("create: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if strings.Contains(rec.Header().Get("Location"), "pw") {
		t.Fatal("secret in redirect")
	}
	first := c.get("/admin/users")
	if !secretRe.MatchString(first.Body.String()) {
		t.Fatal("secret not shown after redirect")
	}
	if second := c.get("/admin/users"); secretRe.MatchString(second.Body.String()) {
		t.Fatal("secret shown twice")
	}
	// Another admin's session never sees it.
	var meiID int64
	e.db.QueryRow(`SELECT id FROM users WHERE username='mei'`).Scan(&meiID)
	rec = c.post(fmt.Sprintf("/admin/users/%d/reset-password", meiID), url.Values{"csrf_token": {csrf}}, adminOrig)
	if rec.Code != 303 {
		t.Fatalf("reset: %d", rec.Code)
	}
	other := e.client()
	other.cookies = map[string]*http.Cookie{}
	if strings.Contains(other.get("/admin/users").Body.String(), `class="secret"`) {
		t.Fatal("secret leaked")
	}
	if !secretRe.MatchString(c.get("/admin/users").Body.String()) {
		t.Fatal("reset secret not shown")
	}
}

// Codex M3 P3: a stale folder fingerprint shows the refreshed preview (409).
func TestFolderDeleteConflictShowsFreshPreview(t *testing.T) {
	e := newTEnv(t)
	wang := e.user("wang", domain.RoleUser)
	e.user("boss", domain.RoleAdmin)
	e.publishAs(wang, "em/a", "<title>A</title>")
	c, csrf := e.login("boss", "password-boss")
	var em int64
	e.db.QueryRow(`SELECT id FROM nodes WHERE path='em'`).Scan(&em)
	pv := c.get(fmt.Sprintf("/admin/folders/%d/delete", em))
	fp := regexp.MustCompile(`name="fingerprint" value="([^"]+)"`).FindStringSubmatch(pv.Body.String())
	e.publishAs(wang, "em/new-page", "<title>新頁</title>")
	rec := c.post(fmt.Sprintf("/admin/folders/%d/delete", em), url.Values{"csrf_token": {csrf}, "fingerprint": {fp[1]}}, adminOrig)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "新頁") || !strings.Contains(rec.Body.String(), "有變動") {
		t.Fatalf("conflict: %d", rec.Code)
	}
}

func TestUploadReplaceFreesQuota(t *testing.T) {
	e := newTEnv(t)
	e.user("wang", domain.RoleUser)
	c, csrf := e.login("wang", "password-wang")
	prev := ""
	for i := 0; i < 6; i++ {
		parts := []mpPart{{"file", "a.html", "x"}}
		if prev != "" {
			parts = append([]mpPart{{"replace", "", prev}}, parts...)
		}
		rec := c.postMultipart("/uploads", csrf, parts...)
		if rec.Code != 201 {
			t.Fatalf("upload %d: %d %s", i, rec.Code, rec.Body.String())
		}
		prev = jsonOf(t, rec)["upload_id"].(string)
	}
	if n := countRows(t, e, `SELECT count(*) FROM uploads`); n != 1 {
		t.Fatalf("%d pending uploads", n)
	}
}
