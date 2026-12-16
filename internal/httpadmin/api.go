package httpadmin

import (
	"net/http"
	"strconv"
	"strings"

	"pagehub/internal/auth"
	"pagehub/internal/domain"
	"pagehub/internal/service"
)

const apiActorKey ctxKey = 3

type apiUser struct {
	actor domain.Actor
	acc   service.Account
}

// api serves /api/v1/*: Bearer only, no cookies, no CORS (§5, §17.1).
func (s *server) api() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/v1/whoami", s.apiWhoami)
	m.HandleFunc("GET /api/v1/check", s.apiCheck)
	m.HandleFunc("GET /api/v1/pages", s.apiPages)
	m.HandleFunc("POST /api/v1/publish", s.apiPublish)
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.Header().Set("Allow", "GET, POST")
			writeJSONError(w, r, apiErr(405, "invalid_request", "不支援 CORS 預檢。"))
			return
		}
		writeJSONError(w, r, apiErr(404, "not_found", "找不到這個 API。"))
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			m.ServeHTTP(w, r)
			return
		}
		if !s.apiIPLimit.Allow(clientIP(r)) {
			writeJSONError(w, r, apiErr(429, "rate_limited", "請求太頻繁，請稍後再試。"))
			return
		}
		h := r.Header.Get("Authorization")
		token, ok := strings.CutPrefix(h, "Bearer ")
		if !ok || token == "" {
			writeJSONError(w, r, apiErr(401, "unauthorized", "需要 Authorization: Bearer <token>。到「AI 發佈」頁產生 token。"))
			return
		}
		if !s.apiLimit.Allow(auth.Hash(token)) {
			writeJSONError(w, r, apiErr(429, "rate_limited", "請求太頻繁，請稍後再試。"))
			return
		}
		actor, acc, err := s.Svc.AuthenticateToken(r.Context(), token)
		if err != nil {
			s.logErr(r, err)
			writeJSONError(w, r, toAPIError(err))
			return
		}
		u := &apiUser{actor: actor, acc: acc}
		m.ServeHTTP(w, r.WithContext(contextWith(r, apiActorKey, u)))
	})
}

func apiUserFrom(r *http.Request) *apiUser { return r.Context().Value(apiActorKey).(*apiUser) }

func (s *server) apiWhoami(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, apiUserFrom(r).acc)
}

func (s *server) apiCheck(w http.ResponseWriter, r *http.Request) {
	res, err := s.Svc.CheckPath(r.Context(), apiUserFrom(r).actor, r.URL.Query().Get("path"))
	if err != nil {
		s.logErr(r, err)
		writeJSONError(w, r, toAPIError(err))
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type apiPage struct {
	ID        int64  `json:"id"`
	Path      string `json:"path"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	Entry     string `json:"entry"`
	Revision  int64  `json:"revision"`
	UpdatedAt string `json:"updated_at"`
}

func (s *server) apiPages(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, after := 50, int64(0)
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			writeJSONError(w, r, apiErr(400, "invalid_request", "limit 需為 1～200。"))
			return
		}
		limit = n
	}
	if v := q.Get("after_id"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeJSONError(w, r, apiErr(400, "invalid_request", "after_id 不正確。"))
			return
		}
		after = n
	}
	pages, err := s.Svc.ListMyPages(r.Context(), apiUserFrom(r).actor, limit, after)
	if err != nil {
		s.logErr(r, err)
		writeJSONError(w, r, toAPIError(err))
		return
	}
	out := struct {
		Pages       []apiPage `json:"pages"`
		NextAfterID *int64    `json:"next_after_id"`
	}{Pages: []apiPage{}}
	for _, p := range pages {
		out.Pages = append(out.Pages, apiPage{ID: p.ID, Path: p.Path, Title: p.Title, URL: p.URL, Entry: p.Entry, Revision: p.Revision, UpdatedAt: p.UpdatedAt.Format("2006-01-02T15:04:05Z")})
	}
	if len(pages) == limit {
		last := pages[len(pages)-1].ID
		out.NextAfterID = &last
	}
	writeJSON(w, http.StatusOK, out)
}

var publishFields = map[string]bool{"path": true, "entry": true, "overwrite": true, "expected_revision": true}

func (s *server) apiPublish(w http.ResponseWriter, r *http.Request) {
	u := apiUserFrom(r)
	fail := func(err error) {
		s.logErr(r, err)
		writeJSONError(w, r, toAPIError(err))
	}
	up, release, err := s.parseUpload(w, r, u.actor, publishFields, true)
	if err != nil {
		fail(err)
		return
	}
	defer release()
	ow, err := boolField(up.fields["overwrite"], has(up.fields, "overwrite"))
	if err != nil {
		fail(err)
		return
	}
	rev, err := revisionField(up.fields["expected_revision"], has(up.fields, "expected_revision"))
	if err != nil {
		fail(err)
		return
	}
	src, closeSrc, err := up.source()
	if err != nil {
		fail(err)
		return
	}
	defer closeSrc()
	res, err := s.Svc.PublishDirect(r.Context(), u.actor, src, service.PublishCommand{
		Path: up.fields["path"], Entry: up.fields["entry"], Overwrite: ow, ExpectedRevision: rev,
	})
	if err != nil {
		fail(err)
		return
	}
	status := http.StatusOK
	if res.Result == domain.ResultCreated {
		status = http.StatusCreated
	}
	writeJSON(w, status, res)
}

func has(m map[string]string, k string) bool { _, ok := m[k]; return ok }
