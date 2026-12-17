package httpadmin

import (
	"fmt"
	"net/http"

	"pagehub/internal/service"
	"pagehub/internal/web"
)

func (s *server) routesM4() {
	m := s.mux
	m.HandleFunc("GET /llms.txt", s.llmsTxt)
	m.HandleFunc("GET /skill/pagehub-publish.zip", s.skillZip)
	m.Handle("GET /ai", s.web(s.aiPage, 0))
	m.Handle("POST /tokens", s.web(s.createToken, mutation))
	m.Handle("POST /tokens/{id}/revoke", s.web(s.revokeToken, mutation))
}

// skillInfo uses the configured/detected public URLs, never the request
// Host (§19: anonymous requests must not decide shared URLs).
func (s *server) skillInfo() web.SkillInfo {
	return web.SkillInfo{AdminURL: s.AdminURL(), ViewURL: s.ViewURL(), Version: s.Version}
}

func (s *server) llmsTxt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(web.LLMsText(s.skillInfo()))
}

func (s *server) skillZip(w http.ResponseWriter, r *http.Request) {
	b, err := web.SkillZip(s.skillInfo())
	if err != nil {
		s.Logger.Error("skill zip", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="pagehub-publish.zip"`)
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(b)
}

type aiData struct {
	AdminURL    string
	SetupBash   string
	SetupPS     string
	InstallBash string
	InstallPS   string
	Version     string
	Date        string
	Skill       string
	Tokens      []service.TokenInfo
	NewToken    string
}

func installCommands(adminURL string) (bash, ps string) {
	zipURL := adminURL + "skill/pagehub-publish.zip"
	bash = fmt.Sprintf(`t=$(mktemp -t pagehub-skill.XXXXXX) && curl --fail -sS -o "$t" "%s" && unzip -tq "$t" >/dev/null && mkdir -p ~/.claude/skills && unzip -oq "$t" -d ~/.claude/skills && rm -f "$t" && echo "已安裝到 ~/.claude/skills/pagehub-publish"`, zipURL)
	// Every step must succeed before the success message; temp files are
	// removed in finally (Codex M4: Windows PowerShell continues after
	// non-terminating errors by default).
	ps = fmt.Sprintf(`$t = Join-Path $env:TEMP ("pagehub-skill-" + [guid]::NewGuid()); $z = "$t.zip"; try { curl.exe --fail -sS -o $z "%s"; if ($LASTEXITCODE -ne 0) { throw "下載失敗（curl $LASTEXITCODE）" }; Expand-Archive -LiteralPath $z -DestinationPath $t -Force -ErrorAction Stop; $md = Join-Path $t "pagehub-publish\SKILL.md"; if (-not (Test-Path -LiteralPath $md)) { throw "zip 內容不正確" }; $dst = Join-Path $HOME ".claude\skills\pagehub-publish"; New-Item -ItemType Directory -Force -Path $dst -ErrorAction Stop | Out-Null; Copy-Item -LiteralPath $md -Destination $dst -Force -ErrorAction Stop; "已安裝到 $dst" } finally { Remove-Item -LiteralPath $z, $t -Recurse -Force -ErrorAction SilentlyContinue }`, zipURL)
	return
}

// setupCommands write the config file after prompting for the token, so the
// token never passes through the AI conversation (Codex M4).
func setupCommands(adminURL string) (bash, ps string) {
	bash = fmt.Sprintf(`mkdir -p ~/.config/pagehub && printf 'pagehub token: '; stty -echo 2>/dev/null; read -r T; stty echo 2>/dev/null; echo; [ -n "$T" ] && (umask 077 && printf '{"server":"%%s","token":"%%s"}\n' "%s" "$T" > ~/.config/pagehub/config) && chmod 600 ~/.config/pagehub/config; unset T`, adminURL)
	ps = fmt.Sprintf(`$s = Read-Host 'pagehub token' -AsSecureString; $t = [Runtime.InteropServices.Marshal]::PtrToStringBSTR([Runtime.InteropServices.Marshal]::SecureStringToBSTR($s)); New-Item -ItemType Directory -Force "$HOME\.config\pagehub" | Out-Null; [IO.File]::WriteAllText("$HOME\.config\pagehub\config", (@{ server = "%s"; token = $t } | ConvertTo-Json -Compress)); Remove-Variable s, t`, adminURL)
	return
}

var aiMessages = map[string]string{"revoked": "token 已撤銷。"}

func (s *server) renderAI(w http.ResponseWriter, r *http.Request, status int, newToken, errMsg string) {
	u, _ := userFrom(r)
	tokens, err := s.Svc.ListTokens(r.Context(), actorOf(u))
	if err != nil {
		s.logErr(r, err)
		s.errorPage(w, r, 500, "無法載入", "伺服器內部錯誤。")
		return
	}
	info := s.skillInfo()
	bash, ps := installCommands(info.AdminURL)
	p := s.page(r, "AI 發佈", "ai")
	p.Flash = aiMessages[r.URL.Query().Get("m")]
	p.Error = errMsg
	sb, sp := setupCommands(info.AdminURL)
	p.Data = aiData{AdminURL: info.AdminURL, InstallBash: bash, InstallPS: ps, SetupBash: sb, SetupPS: sp, Version: s.Version, Date: web.BuildDate,
		Skill: string(web.SkillMarkdown(info)), Tokens: tokens, NewToken: newToken}
	s.render(w, r, status, "ai", p)
}

func (s *server) aiPage(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	tok, _ := s.secrets.take(u.token, "token", s.Now()).(string)
	s.renderAI(w, r, http.StatusOK, tok, "")
}

// createToken shows the new token once, on the page it redirects to (§10.1).
func (s *server) createToken(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	tok, _, err := s.Svc.CreateToken(r.Context(), actorOf(u), r.PostFormValue("name"))
	if err != nil {
		s.logErr(r, err)
		status, _, msg := errorInfo(err)
		s.renderAI(w, r, status, "", msg)
		return
	}
	s.secrets.put(u.token, "token", tok, s.Now())
	http.Redirect(w, r, "/ai", http.StatusSeeOther)
}

func (s *server) revokeToken(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.Svc.RevokeToken(r.Context(), actorOf(u), id); err != nil {
		s.logErr(r, err)
		status, _, msg := errorInfo(err)
		s.renderAI(w, r, status, "", msg)
		return
	}
	http.Redirect(w, r, "/ai?m=revoked", http.StatusSeeOther)
}
