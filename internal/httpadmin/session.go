package httpadmin

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"pagehub/internal/auth"
	"pagehub/internal/domain"
	"pagehub/internal/service"
)

const (
	sessionCookie    = "pagehub_session"
	loginCSRFCookie  = "pagehub_login_csrf"
	sessionCookieAge = 7 * 24 * time.Hour
)

type ctxUser struct {
	acc   service.Account
	sess  service.Session
	token string
}

const userKey ctxKey = 2

func userFrom(r *http.Request) (*ctxUser, bool) {
	u, ok := r.Context().Value(userKey).(*ctxUser)
	return u, ok
}

func actorOf(u *ctxUser) domain.Actor {
	return domain.Actor{UserID: u.acc.ID, Role: u.acc.Role, Source: domain.SourceWeb}
}

type webOpt int

const (
	mutation        webOpt = 1 << iota // Origin + CSRF required
	allowMustChange                    // reachable before the forced password change
	adminOnly
	jsonErrors // fetch endpoints: errors as JSON, no redirects
)

func setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: int(sessionCookieAge / time.Second)})
}

func clearCookie(w http.ResponseWriter, name, path string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: path, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

// sessionTokens returns every pagehub_session cookie value; more than one
// means a page may have planted one (cookie tossing, §5).
func sessionTokens(r *http.Request) []string {
	var out []string
	for _, c := range r.Cookies() {
		if c.Name == sessionCookie {
			out = append(out, c.Value)
		}
	}
	return out
}

// sessionToken returns the single session cookie value; dup reports that
// more than one arrived.
func sessionToken(r *http.Request) (token string, dup bool) {
	all := sessionTokens(r)
	if len(all) == 1 {
		return all[0], false
	}
	return "", len(all) > 1
}

// sameOrigin implements §17.1: Origin must equal this admin origin exactly;
// without Origin, the Referer's origin must; neither is a failure.
func sameOrigin(r *http.Request) bool {
	want := "http://" + r.Host
	if o := r.Header.Get("Origin"); o != "" {
		return o == want
	}
	if ref := r.Header.Get("Referer"); ref != "" {
		u, err := url.Parse(ref)
		return err == nil && u.Scheme+"://"+u.Host == want
	}
	return false
}

func csrfToken(r *http.Request) string {
	if t := r.Header.Get("X-CSRF-Token"); t != "" {
		return t
	}
	return r.PostFormValue("csrf_token")
}

// web wraps a session-authenticated route.
func (s *server) web(h http.HandlerFunc, opt webOpt) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fail := func(status int, code, msg string) {
			if opt&jsonErrors != 0 {
				writeJSONError(w, r, apiErr(status, code, msg))
				return
			}
			if status == http.StatusUnauthorized {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			}
			s.errorPage(w, r, status, "無法完成", msg)
		}
		token, dup := sessionToken(r)
		if dup {
			// Possibly a cookie planted by a published page: end every
			// session presented and make the user log in again.
			for _, t := range sessionTokens(r) {
				s.Svc.DeleteSession(r.Context(), t)
			}
			clearCookie(w, sessionCookie, "/")
			if opt&jsonErrors != 0 {
				writeJSONError(w, r, apiErr(401, "unauthorized", "登入狀態異常，請重新登入。"))
				return
			}
			http.Redirect(w, r, "/login?m=reauth", http.StatusSeeOther)
			return
		}
		sess, acc, ok, err := s.Svc.SessionUser(r.Context(), token)
		if err != nil {
			fail(http.StatusInternalServerError, "internal_error", "伺服器內部錯誤。")
			return
		}
		if !ok {
			if token != "" {
				clearCookie(w, sessionCookie, "/")
			}
			fail(http.StatusUnauthorized, "unauthorized", "請先登入。")
			return
		}
		if opt&mutation != 0 {
			if !sameOrigin(r) || !auth.Equal(csrfToken(r), sess.CSRF) {
				fail(http.StatusForbidden, "csrf_failed", "請求來源驗證失敗，請重新整理頁面後再試。")
				return
			}
		}
		if acc.MustChange && opt&allowMustChange == 0 {
			if opt&jsonErrors != 0 {
				writeJSONError(w, r, apiErr(403, "forbidden", "請先設定新密碼。"))
				return
			}
			http.Redirect(w, r, "/password", http.StatusSeeOther)
			return
		}
		if opt&adminOnly != 0 && acc.Role != domain.RoleAdmin {
			fail(http.StatusForbidden, "forbidden", "只有管理者可以使用這個頁面。")
			return
		}
		u := &ctxUser{acc: acc, sess: sess, token: token}
		h(w, r.WithContext(context.WithValue(r.Context(), userKey, u)))
	})
}

func (s *server) adminNames(r *http.Request) []string {
	names, err := s.Svc.AdminNames(r.Context())
	if err != nil {
		s.Logger.Warn("admin names", "err", err)
	}
	return names
}

type loginData struct {
	Username string
	Admins   []string
}

var loginMessages = map[string]string{
	"reauth":    "登入狀態異常，已登出，請重新登入。",
	"loggedout": "已登出。",
}

func (s *server) loginPage(w http.ResponseWriter, r *http.Request) {
	if token, dup := sessionToken(r); token != "" && !dup {
		if _, _, ok, _ := s.Svc.SessionUser(r.Context(), token); ok {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}
	csrf := auth.NewSecret()
	http.SetCookie(w, &http.Cookie{Name: loginCSRFCookie, Value: csrf, Path: "/login", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 3600})
	p := s.page(r, "登入", "")
	p.CSRF = csrf
	p.Flash = loginMessages[r.URL.Query().Get("m")]
	p.Data = loginData{Admins: s.adminNames(r)}
	s.render(w, r, http.StatusOK, "login", p)
}

func (s *server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	username := r.PostFormValue("username")
	again := func(status int, msg string) {
		csrf := auth.NewSecret()
		http.SetCookie(w, &http.Cookie{Name: loginCSRFCookie, Value: csrf, Path: "/login", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 3600})
		p := s.page(r, "登入", "")
		p.CSRF = csrf
		p.Error = msg
		p.Data = loginData{Username: username, Admins: s.adminNames(r)}
		s.render(w, r, status, "login", p)
	}
	c, err := r.Cookie(loginCSRFCookie)
	if !sameOrigin(r) || err != nil || !auth.Equal(c.Value, r.PostFormValue("csrf_token")) {
		again(http.StatusForbidden, "頁面已過期或來源不符，請重新登入。")
		return
	}
	if !s.loginLimit.Allow(clientIP(r)) {
		again(http.StatusTooManyRequests, "嘗試太頻繁，請稍後再試。")
		return
	}
	acc, err := s.Svc.Login(r.Context(), username, r.PostFormValue("password"))
	if err != nil {
		status, _, msg := errorInfo(err)
		again(status, msg)
		return
	}
	// Never reuse a session that arrived with the request (§5 cookie tossing).
	for _, old := range sessionTokens(r) {
		s.Svc.DeleteSession(r.Context(), old)
	}
	token, _, err := s.Svc.CreateSession(r.Context(), acc.ID)
	if err != nil {
		again(http.StatusInternalServerError, "伺服器內部錯誤。")
		return
	}
	setSessionCookie(w, token)
	clearCookie(w, loginCSRFCookie, "/login")
	if acc.MustChange {
		http.Redirect(w, r, "/password", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	s.Svc.DeleteSession(r.Context(), u.token)
	clearCookie(w, sessionCookie, "/")
	http.Redirect(w, r, "/login?m=loggedout", http.StatusSeeOther)
}

func (s *server) passwordPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "password", s.page(r, "設定新密碼", ""))
}

func (s *server) passwordSubmit(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	newPw := r.PostFormValue("new_password")
	fail := func(status int, msg string) {
		p := s.page(r, "設定新密碼", "")
		p.Error = msg
		s.render(w, r, status, "password", p)
	}
	if newPw != r.PostFormValue("confirm_password") {
		fail(http.StatusBadRequest, "兩次輸入的新密碼不一致。")
		return
	}
	if err := s.Svc.ChangePassword(r.Context(), actorOf(u), r.PostFormValue("old_password"), newPw); err != nil {
		status, _, msg := errorInfo(err)
		fail(status, msg)
		return
	}
	// All sessions were revoked; continue with a fresh one.
	token, _, err := s.Svc.CreateSession(r.Context(), u.acc.ID)
	if err != nil {
		fail(http.StatusInternalServerError, "伺服器內部錯誤。")
		return
	}
	setSessionCookie(w, token)
	http.Redirect(w, r, "/?m=password", http.StatusSeeOther)
}
