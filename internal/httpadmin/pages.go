package httpadmin

import (
	"context"
	"net/http"
	"sort"
	"strconv"

	"pagehub/internal/service"
)

func contextWith(r *http.Request, k ctxKey, v any) context.Context {
	return context.WithValue(r.Context(), k, v)
}

type mineData struct {
	Pages      []service.PageInfo
	TotalBytes int64
}

var mineMessages = map[string]string{
	"deleted":  "頁面已刪除。",
	"password": "密碼已更新。",
}

var mineErrors = map[string]string{
	"revision_conflict": "頁面在你確認後已被更新，請重新確認後再刪除。",
	"forbidden":         "只有擁有者或管理者可以刪除這個頁面。",
	"not_found":         "找不到這個頁面，可能已被刪除。",
}

func (s *server) minePage(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	var all []service.PageInfo
	var after int64
	for {
		batch, err := s.Svc.ListMyPages(r.Context(), actorOf(u), 200, after)
		if err != nil {
			s.logErr(r, err)
			s.errorPage(w, r, http.StatusInternalServerError, "無法載入", "伺服器內部錯誤。")
			return
		}
		all = append(all, batch...)
		if len(batch) < 200 {
			break
		}
		after = batch[len(batch)-1].ID
	}
	sort.Slice(all, func(i, j int) bool { return all[i].UpdatedAt.After(all[j].UpdatedAt) })
	d := mineData{Pages: all}
	for _, p := range all {
		d.TotalBytes += p.SizeBytes
	}
	p := s.page(r, "我的頁面", "mine")
	p.Flash = mineMessages[r.URL.Query().Get("m")]
	if e := r.URL.Query().Get("e"); e != "" {
		p.Error = mineErrors[e]
		if p.Error == "" {
			p.Error = "操作失敗，請再試一次。"
		}
	}
	p.Data = d
	s.render(w, r, http.StatusOK, "mine", p)
}

func (s *server) deletePage(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r)
	back := r.PostFormValue("back")
	if back != "/admin/pages" {
		back = "/"
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Redirect(w, r, back+"?e=not_found", http.StatusSeeOther)
		return
	}
	rev, err := revisionField(r.PostFormValue("expected_revision"), true)
	if err == nil && rev == nil {
		err = badReq("缺少 expected_revision。")
	}
	if err != nil {
		http.Redirect(w, r, back+"?e=invalid_request", http.StatusSeeOther)
		return
	}
	if err := s.Svc.DeletePage(r.Context(), actorOf(u), id, rev); err != nil {
		s.logErr(r, err)
		_, code, _ := errorInfo(err)
		http.Redirect(w, r, back+"?e="+code, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"?m=deleted", http.StatusSeeOther)
}

// routesM3 is filled in by the web management milestone.
func (s *server) routesM3() {}
