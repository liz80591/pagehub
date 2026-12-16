package httpadmin

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"pagehub/internal/domain"
)

func TestLLMsTxtPublicAndUsesConfiguredURL(t *testing.T) {
	e := newTEnv(t)
	req := httptest.NewRequest("GET", "http://localhost:8766/llms.txt", nil)
	req.Host = "localhost:8766" // anonymous Host must not decide URLs
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/markdown") {
		t.Fatalf("llms.txt: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, want := range []string{adminOrig + "/ai", viewOrigin + "/", "curl.exe", "--fail-with-body", "entry_required", "overwrite_required", "filename=detail/sales.html"} {
		if !strings.Contains(body, want) {
			t.Errorf("llms.txt missing %q", want)
		}
	}
	if strings.Contains(body, "localhost:8766") || regexp.MustCompile(`ph_[A-Za-z0-9]{20,}`).MatchString(body) {
		t.Fatal("llms.txt leaks request host or a token")
	}
}

func TestSkillZipMatchesPreview(t *testing.T) {
	e := newTEnv(t)
	e.user("wang", domain.RoleUser)
	rec := e.client().get("/skill/pagehub-publish.zip")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("zip: %d", rec.Code)
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != 1 || zr.File[0].Name != "pagehub-publish/SKILL.md" {
		t.Fatalf("zip entries: %v", zr.File)
	}
	f, _ := zr.File[0].Open()
	md, _ := io.ReadAll(f)
	if !strings.HasPrefix(string(md), "---\nname: pagehub-publish\n") || !strings.Contains(string(md), adminOrig+"/llms.txt") {
		t.Fatalf("SKILL.md: %.200s", md)
	}
	c, _ := e.login("wang", "password-wang")
	page := c.get("/ai").Body.String()
	// The preview shows the same file (HTML-escaped).
	if !strings.Contains(page, "name: pagehub-publish") || !strings.Contains(page, "絕不詢問、也不保存帳號密碼") {
		t.Fatal("preview differs from shipped SKILL.md")
	}
	if !strings.Contains(page, adminOrig+"/skill/pagehub-publish.zip") || !strings.Contains(page, "curl.exe") {
		t.Fatal("install commands missing")
	}
}

var tokenRe = regexp.MustCompile(`<div class="secret"><span>(ph_[0-9A-Za-z]+)</span>`)

func TestTokensFromAIPage(t *testing.T) {
	e := newTEnv(t)
	e.user("wang", domain.RoleUser)
	e.user("lee", domain.RoleUser)
	c, csrf := e.login("wang", "password-wang")
	rec := c.post("/tokens", url.Values{"csrf_token": {csrf}, "name": {"我的 MacBook"}}, adminOrig)
	if rec.Code != 303 || rec.Header().Get("Location") != "/ai" {
		t.Fatalf("token create should redirect: %d", rec.Code)
	}
	rec = c.get("/ai")
	m := tokenRe.FindStringSubmatch(rec.Body.String())
	if rec.Code != 200 || m == nil {
		t.Fatalf("create token: %d", rec.Code)
	}
	tok := m[1]
	if again := c.get("/ai").Body.String(); strings.Contains(again, tok) || !strings.Contains(again, "我的 MacBook") {
		t.Fatal("token shown again or not listed")
	}
	if r := (apiClient{e: e, token: tok}).req("GET", "/api/v1/whoami", nil, ""); r.Code != 200 {
		t.Fatalf("new token rejected: %d", r.Code)
	}
	if rec := c.post("/tokens", url.Values{"csrf_token": {csrf}, "name": {""}}, adminOrig); rec.Code != 400 {
		t.Fatalf("empty name: %d", rec.Code)
	}
	var id int64
	e.db.QueryRow(`SELECT id FROM api_tokens WHERE name = '我的 MacBook'`).Scan(&id)
	l, lcsrf := e.login("lee", "password-lee")
	if rec := l.post(fmt.Sprintf("/tokens/%d/revoke", id), url.Values{"csrf_token": {lcsrf}}, adminOrig); rec.Code == 303 {
		t.Fatal("other user revoked the token")
	}
	if r := (apiClient{e: e, token: tok}).req("GET", "/api/v1/whoami", nil, ""); r.Code != 200 {
		t.Fatal("token revoked by someone else")
	}
	if rec := c.post(fmt.Sprintf("/tokens/%d/revoke", id), url.Values{"csrf_token": {csrf}}, adminOrig); rec.Header().Get("Location") != "/ai?m=revoked" {
		t.Fatalf("revoke: %d", rec.Code)
	}
	if r := (apiClient{e: e, token: tok}).req("GET", "/api/v1/whoami", nil, ""); r.Code != 401 {
		t.Fatalf("revoked token accepted: %d", r.Code)
	}
}
