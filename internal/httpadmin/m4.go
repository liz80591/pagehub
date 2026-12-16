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
	ps = fmt.Sprintf(`$t = Join-Path $env:TEMP ("pagehub-skill-" + [guid]::NewGuid() + ".zip"); curl.exe --fail -sS -o $t "%s"; if ($LASTEXITCODE -eq 0) { New-Item -ItemType Directory -Force "$HOME\.claude\skills" | Out-Null; Expand-Archive -Path $t -DestinationPath "$HOME\.claude\skills" -Force; Remove-Item $t; "已安裝到 $HOME\.claude\skills\pagehub-publish" }`, zipURL)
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
	p.Data = aiData{AdminURL: info.AdminURL, InstallBash: bash, InstallPS: ps, Version: s.Version, Date: web.BuildDate,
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
