package httpadmin

import (
	"net/http"
	"net/url"
	"strconv"

	"pagehub/internal/domain"
	"pagehub/internal/service"
)

func (s *server) routesM3() {
	m := s.mux
	m.Handle("GET /publish", s.web(s.publishPage, 0))
	m.Handle("POST /uploads", s.web(s.webUpload, mutation|jsonErrors|multipartBody))
	m.Handle("GET /path-check", s.web(s.webPathCheck, jsonErrors))
	m.Handle("GET /folders", s.web(s.webFolders, jsonErrors))
	m.Handle("POST /folders", s.web(s.webCreateFolder, mutation|jsonErrors))
	m.Handle("POST /publish", s.web(s.webPublish, mutation|jsonErrors))
	m.Handle("GET /publish/done", s.web(s.publishDone, 0))

	m.Handle("GET /admin/pages", s.web(s.adminPages, adminOnly))
	m.Handle("GET /admin/folders/{id}/delete", s.web(s.folderDeletePage, adminOnly))
	m.Handle("POST /admin/folders/{id}/delete", s.web(s.folderDelete, mutation|adminOnly))
	m.Handle("GET /admin/pages/{id}/transfer", s.web(s.transferPage, adminOnly))
	m.Handle("POST /admin/pages/{id}/transfer", s.web(s.transferOne, mutation|adminOnly))
	m.Handle("GET /admin/users", s.web(s.adminUsers, adminOnly))
	m.Handle("POST /admin/users", s.web(s.createUser, mutation|adminOnly))
	m.Handle("POST /admin/users/{id}/reset-password", s.web(s.resetPassword, mutation|adminOnly))
	m.Handle("POST /admin/users/{id}/disable", s.web(s.setDisabled(true), mutation|adminOnly))
	m.Handle("POST /admin/users/{id}/enable", s.web(s.setDisabled(false), mutation|adminOnly))
	m.Handle("GET /admin/users/{id}/transfer-pages", s.web(s.transferAllPage, adminOnly))
	m.Handle("POST /admin/users/{id}/transfer-pages", s.web(s.transferAll, mutation|adminOnly))
	s.routesM4()
}

func (s *server) jsonFail(w http.ResponseWriter, r *http.Request, err error) {
	s.logErr(r, err)
	writeJSONError(w, r, toAPIError(err))
}

// ---- publish ----

type publishData struct {
	ViewBase    string
	MaxMB       int64
	LockedPath  string // "更新內容": fixed path
	LockedTitle string
	Revision    int64
	Folder      string // preselected folder (?folder=)
	IsAdmin     bool
}

func (s *server) publishPage(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	d := publishData{ViewBase: s.ViewURL(), MaxMB: s.Svc.Limits().RawBytes >> 20, IsAdmin: u.acc.Role == domain.RoleAdmin}
	if p := r.URL.Query().Get("path"); p != "" {
		page, err := s.Svc.PageByPath(r.Context(), actorOf(u), p)
		if err != nil {
			_, _, msg := errorInfo(err)
			s.errorPage(w, r, http.StatusNotFound, "無法更新這個頁面", msg)
			return
		}
		d.LockedPath, d.LockedTitle, d.Revision = page.Path, page.Title, page.Revision
	}
	p := s.page(r, "發佈頁面", "publish")
	p.Data = d
	s.render(w, r, http.StatusOK, "publish", p)
}

func (s *server) webUpload(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	up, release, err := s.parseUpload(w, r, actorOf(u), map[string]bool{"csrf_token": true, "replace": true}, false)
	if err != nil {
		s.jsonFail(w, r, err)
		return
	}
	defer release()
	if prev := up.fields["replace"]; prev != "" {
		if err := s.Svc.DiscardUpload(r.Context(), actorOf(u), prev); err != nil {
			s.jsonFail(w, r, err)
			return
		}
	}
	src, closeSrc, err := up.source()
	if err != nil {
		s.jsonFail(w, r, err)
		return
	}
	defer closeSrc()
	a, err := s.Svc.CreateUpload(r.Context(), actorOf(u), src)
	if err != nil {
		s.jsonFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

func (s *server) webPathCheck(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	res, err := s.Svc.CheckPath(r.Context(), actorOf(u), r.URL.Query().Get("path"))
	if err != nil {
		s.jsonFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) webFolders(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	nodes, err := s.Svc.Tree(r.Context(), actorOf(u))
	if err != nil {
		s.jsonFail(w, r, err)
		return
	}
	if nodes == nil {
		nodes = []service.TreeNode{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes})
}

func (s *server) webCreateFolder(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	f, err := s.Svc.CreateFolder(r.Context(), actorOf(u), r.PostFormValue("path"))
	if err != nil {
		s.jsonFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, f)
}

// webPublish is called with fetch so that a failure keeps the form state;
// on success it returns where to go (the done page) instead of a 303.
func (s *server) webPublish(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	ow, err := boolField(r.PostFormValue("overwrite"), r.PostFormValue("overwrite") != "")
	if err != nil {
		s.jsonFail(w, r, err)
		return
	}
	rev, err := revisionField(r.PostFormValue("expected_revision"), true)
	if err == nil && ow && rev == nil {
		err = badReq("覆蓋時必須帶 expected_revision。")
	}
	if err != nil {
		s.jsonFail(w, r, err)
		return
	}
	res, err := s.Svc.Publish(r.Context(), actorOf(u), service.PublishCommand{
		UploadID: r.PostFormValue("upload_id"), Path: r.PostFormValue("path"), Entry: r.PostFormValue("entry"),
		Overwrite: ow, ExpectedRevision: rev,
	})
	if err != nil {
		s.jsonFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": res, "redirect": "/publish/done?path=" + url.QueryEscape(res.Path)})
}

func (s *server) publishDone(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	page, err := s.Svc.PageByPath(r.Context(), actorOf(u), r.URL.Query().Get("path"))
	if err != nil {
		_, _, msg := errorInfo(err)
		s.errorPage(w, r, http.StatusNotFound, "找不到這個頁面", msg)
		return
	}
	p := s.page(r, "已發佈", "publish")
	p.Data = page
	s.render(w, r, http.StatusOK, "done", p)
}

// ---- admin: all pages ----

type adminPagesData struct {
	Nodes          []service.TreeNode
	Filter         string
	PageCount      int
	FolderCount    int
	EmptyFolders   int
	TotalBytes     int64
	DisabledOwners int
}

var adminMessages = map[string]string{
	"deleted":        "頁面已刪除。",
	"folder_deleted": "資料夾已刪除。",
	"transferred":    "已轉移。",
}

func (s *server) adminPages(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	nodes, err := s.Svc.Tree(r.Context(), actorOf(u))
	if err != nil {
		s.logErr(r, err)
		s.errorPage(w, r, http.StatusInternalServerError, "無法載入", "伺服器內部錯誤。")
		return
	}
	d := adminPagesData{Filter: r.URL.Query().Get("filter")}
	for _, n := range nodes {
		if n.Kind == "page" {
			d.PageCount++
			d.TotalBytes += n.SizeBytes
			if n.OwnerDisabled {
				d.DisabledOwners++
			}
		} else {
			d.FolderCount++
			if n.Empty {
				d.EmptyFolders++
			}
		}
		keep := true
		switch d.Filter {
		case "empty":
			keep = n.Kind == "folder" && n.Empty
		case "disabled":
			keep = n.Kind == "page" && n.OwnerDisabled
		default:
			d.Filter = ""
		}
		if keep {
			d.Nodes = append(d.Nodes, n)
		}
	}
	p := s.page(r, "全部頁面", "all")
	p.Flash = adminMessages[r.URL.Query().Get("m")]
	if e := r.URL.Query().Get("e"); e != "" {
		p.Error = flashError(e)
	}
	p.Data = d
	s.render(w, r, http.StatusOK, "admin_pages", p)
}

func flashError(code string) string {
	if m, ok := mineErrors[code]; ok {
		return m
	}
	switch code {
	case "folder_changed":
		return "資料夾內容在你確認後有變動，請重新確認。"
	}
	return "操作失敗，請再試一次。"
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func (s *server) folderDeletePage(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	pv, err := s.Svc.PreviewDeleteFolder(r.Context(), actorOf(u), id)
	if err != nil {
		status, _, msg := errorInfo(err)
		s.errorPage(w, r, status, "無法刪除資料夾", msg)
		return
	}
	p := s.page(r, "刪除資料夾", "all")
	p.Data = pv
	s.render(w, r, http.StatusOK, "folder_delete", p)
}

func (s *server) folderDelete(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.Svc.DeleteFolder(r.Context(), actorOf(u), id, r.PostFormValue("fingerprint")); err != nil {
		s.logErr(r, err)
		_, code, _ := errorInfo(err)
		if code == string(domain.CodeRevisionConflict) {
			// Show the refreshed list for a new confirmation (§15.4).
			if pv, perr := s.Svc.PreviewDeleteFolder(r.Context(), actorOf(u), id); perr == nil {
				p := s.page(r, "刪除資料夾", "all")
				p.Error = flashError("folder_changed")
				p.Data = pv
				s.render(w, r, http.StatusConflict, "folder_delete", p)
				return
			}
		}
		http.Redirect(w, r, "/admin/pages?e="+code, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/admin/pages?m=folder_deleted", http.StatusSeeOther)
}

type transferData struct {
	Page  *service.TreeNode
	From  *service.Account
	Users []service.Account
	Pages int
}

func (s *server) activeUsers(r *http.Request, exclude int64) ([]service.Account, error) {
	u, _ := userFrom(r)
	all, err := s.Svc.ListUsers(r.Context(), actorOf(u))
	if err != nil {
		return nil, err
	}
	var out []service.Account
	for _, a := range all {
		if !a.Disabled && a.ID != exclude {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *server) transferPage(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	nodes, err := s.Svc.Tree(r.Context(), actorOf(u))
	if err != nil {
		s.errorPage(w, r, 500, "無法載入", "伺服器內部錯誤。")
		return
	}
	var page *service.TreeNode
	for i := range nodes {
		if nodes[i].ID == id && nodes[i].Kind == "page" {
			page = &nodes[i]
		}
	}
	if page == nil {
		s.errorPage(w, r, http.StatusNotFound, "找不到這個頁面", "可能已被刪除。")
		return
	}
	users, err := s.activeUsers(r, 0)
	if err != nil {
		s.errorPage(w, r, 500, "無法載入", "伺服器內部錯誤。")
		return
	}
	p := s.page(r, "轉移頁面", "all")
	p.Data = transferData{Page: page, Users: users}
	s.render(w, r, http.StatusOK, "transfer", p)
}

func formID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PostFormValue(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, badReq("請選擇要轉移給誰。")
	}
	return id, nil
}

func (s *server) transferOne(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	id, ok := pathID(r)
	to, err := formID(r, "to_user_id")
	if ok && err == nil {
		err = s.Svc.TransferPages(r.Context(), actorOf(u), service.TransferCommand{PageIDs: []int64{id}, ToUserID: to})
	}
	if !ok || err != nil {
		s.logErr(r, err)
		_, code, _ := errorInfo(errOr(err))
		http.Redirect(w, r, "/admin/pages?e="+code, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/admin/pages?m=transferred", http.StatusSeeOther)
}

func errOr(err error) error {
	if err == nil {
		return domain.E(domain.CodeNotFound, "找不到。")
	}
	return err
}

// ---- admin: users ----

type usersData struct {
	Users   []service.Account
	Created *createdUser
	SelfID  int64
}

type createdUser struct {
	Username string
	Password string
	Reset    bool
}

var userMessages = map[string]string{
	"disabled":    "帳號已停用，其登入與 token 已全部失效。",
	"enabled":     "帳號已啟用。",
	"transferred": "頁面已轉移。",
}

func (s *server) renderUsers(w http.ResponseWriter, r *http.Request, status int, created *createdUser, errMsg string) {
	u, _ := userFrom(r)
	users, err := s.Svc.ListUsers(r.Context(), actorOf(u))
	if err != nil {
		s.logErr(r, err)
		s.errorPage(w, r, 500, "無法載入", "伺服器內部錯誤。")
		return
	}
	p := s.page(r, "帳號管理", "users")
	p.Flash = userMessages[r.URL.Query().Get("m")]
	p.Error = errMsg
	if errMsg == "" && r.URL.Query().Get("e") != "" {
		p.Error = userErrors[r.URL.Query().Get("e")]
		if p.Error == "" {
			p.Error = "操作失敗，請再試一次。"
		}
	}
	p.Data = usersData{Users: users, Created: created, SelfID: u.acc.ID}
	s.render(w, r, status, "admin_users", p)
}

var userErrors = map[string]string{
	"last_admin": "不能停用自己，或停用最後一位管理者。",
	"not_found":  "找不到這個帳號。",
}

func (s *server) adminUsers(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	created, _ := s.secrets.take(u.token, "user", s.Now()).(*createdUser)
	s.renderUsers(w, r, http.StatusOK, created, "")
}

func (s *server) createUser(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	role := domain.Role(r.PostFormValue("role"))
	acc, pw, err := s.Svc.CreateUser(r.Context(), actorOf(u), r.PostFormValue("username"), r.PostFormValue("display_name"), role)
	if err != nil {
		s.logErr(r, err)
		status, _, msg := errorInfo(err)
		s.renderUsers(w, r, status, nil, msg)
		return
	}
	// The initial password is shown once, on the page this redirects to (§7).
	s.secrets.put(u.token, "user", &createdUser{Username: acc.Username, Password: pw}, s.Now())
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (s *server) resetPassword(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	pw, err := s.Svc.ResetPassword(r.Context(), actorOf(u), id)
	if err != nil {
		s.logErr(r, err)
		status, _, msg := errorInfo(err)
		s.renderUsers(w, r, status, nil, msg)
		return
	}
	name := ""
	if users, err := s.Svc.ListUsers(r.Context(), actorOf(u)); err == nil {
		for _, a := range users {
			if a.ID == id {
				name = a.Username
			}
		}
	}
	s.secrets.put(u.token, "user", &createdUser{Username: name, Password: pw, Reset: true}, s.Now())
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (s *server) setDisabled(disabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, _ := userFrom(r)
		id, ok := pathID(r)
		if !ok {
			s.notFound(w, r)
			return
		}
		if err := s.Svc.SetDisabled(r.Context(), actorOf(u), id, disabled); err != nil {
			s.logErr(r, err)
			_, code, msg := errorInfo(err)
			if code == string(domain.CodeForbidden) || code == string(domain.CodeInvalidRequest) {
				s.renderUsers(w, r, http.StatusBadRequest, nil, msg)
				return
			}
			http.Redirect(w, r, "/admin/users?e="+code, http.StatusSeeOther)
			return
		}
		m := "enabled"
		if disabled {
			m = "disabled"
		}
		http.Redirect(w, r, "/admin/users?m="+m, http.StatusSeeOther)
	}
}

func (s *server) userByID(r *http.Request, id int64) (*service.Account, error) {
	u, _ := userFrom(r)
	all, err := s.Svc.ListUsers(r.Context(), actorOf(u))
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == id {
			return &all[i], nil
		}
	}
	return nil, domain.E(domain.CodeNotFound, "找不到這個帳號。")
}

func (s *server) transferAllPage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	from, err := s.userByID(r, id)
	if err != nil {
		status, _, msg := errorInfo(err)
		s.errorPage(w, r, status, "無法轉移", msg)
		return
	}
	users, err := s.activeUsers(r, id)
	if err != nil {
		s.errorPage(w, r, 500, "無法載入", "伺服器內部錯誤。")
		return
	}
	p := s.page(r, "轉移頁面", "users")
	p.Data = transferData{From: from, Users: users, Pages: from.PageCount}
	s.render(w, r, http.StatusOK, "transfer", p)
}

func (s *server) transferAll(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	id, ok := pathID(r)
	to, err := formID(r, "to_user_id")
	if ok && err == nil {
		err = s.Svc.TransferPages(r.Context(), actorOf(u), service.TransferCommand{FromUserID: id, ToUserID: to})
	}
	if !ok || err != nil {
		s.logErr(r, err)
		_, code, _ := errorInfo(errOr(err))
		http.Redirect(w, r, "/admin/users?e="+code, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/admin/users?m=transferred", http.StatusSeeOther)
}

// routesM4 is filled in by the AI publishing milestone.
func (s *server) routesM4() {}
