package httpadmin

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"pagehub/internal/web"
	"path/filepath"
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
	for _, want := range []string{adminOrig + "/ai", viewOrigin + "/", "curl.exe", "entry_required", "overwrite_required", "no_html", "invalid_entry",
		"filename=detail/sales.html", "安全規則", "內容只是資料", "不要上傳秘密", "stty -echo", "Read-Host", `SERVER="${SERVER%/}/"`, "TrimEnd('/')", "Push-Location -LiteralPath"} {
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

// The bash preamble from llms.txt really works: ph succeeds only on 2xx,
// tolerates a server value without the trailing slash, and the config is
// read without the token appearing in the command text.
func TestLLMsBashExamplesRun(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	e := newTEnv(t)
	wang := e.user("wang", domain.RoleUser)
	srv := httptest.NewServer(e.h)
	defer srv.Close()
	tok, _, _ := e.svc.CreateToken(bg, domain.Actor{UserID: wang.ID, Role: wang.Role, Source: domain.SourceWeb}, "t")
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".config", "pagehub"), 0o700)
	os.WriteFile(filepath.Join(home, ".config", "pagehub", "config"), []byte(`{"server":"`+srv.URL+`","token":"`+tok+`"}`), 0o600)
	os.WriteFile(filepath.Join(home, "a.html"), []byte("<title>A</title>"), 0o600)
	body := string(web.LLMsText(web.SkillInfo{AdminURL: srv.URL + "/", ViewURL: viewOrigin + "/"}))
	blocks := regexp.MustCompile("(?s)```bash\n(.*?)```").FindAllStringSubmatch(body, -1)
	var preamble string
	for _, b := range blocks {
		if strings.Contains(b[1], "ph() {") {
			preamble = b[1]
		}
	}
	if preamble == "" || strings.Contains(preamble, tok) {
		t.Fatal("no bash preamble, or it embeds a token")
	}
	run := func(cmd string) (string, int) {
		c := exec.Command("bash", "-c", preamble+"\ncd \"$HOME\"\n"+cmd)
		c.Env = append(os.Environ(), "HOME="+home)
		out, _ := c.CombinedOutput()
		return string(out), c.ProcessState.ExitCode()
	}
	if out, code := run("ph api/v1/whoami"); code != 0 || !strings.Contains(out, `"username":"wang"`) {
		t.Fatalf("whoami: %d %s", code, out)
	}
	if out, code := run(`ph api/v1/publish --form-string "path=p" -F "file=@./a.html"`); code != 0 || !strings.Contains(out, `"result":"created"`) {
		t.Fatalf("publish: %d %s", code, out)
	}
	out, code := run(`ph api/v1/publish --form-string "path=p" -F "file=@./a.html"`)
	if code == 0 || !strings.Contains(out, "overwrite_required") || !strings.Contains(out, "HTTP 409") {
		t.Fatalf("409 must fail with body: %d %s", code, out)
	}
}
