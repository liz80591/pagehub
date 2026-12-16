package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"pagehub/internal/domain"
	"pagehub/internal/storage"
	"pagehub/internal/store"
	"pagehub/internal/store/storetest"
)

var ctx = context.Background()

type env struct {
	t     *testing.T
	dir   string
	db    *store.DB
	svc   *Service
	admin domain.Actor
	wang  domain.Actor
	lee   domain.Actor
	now   time.Time
}

func newEnv(t *testing.T) *env {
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
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, db: db, now: time.Unix(1_800_000_000, 0)}
	e.admin = domain.Actor{UserID: storetest.AddUser(t, db, "admin", "admin"), Role: domain.RoleAdmin, Source: domain.SourceWeb}
	e.wang = domain.Actor{UserID: storetest.AddUser(t, db, "wang", "user"), Role: domain.RoleUser, Source: domain.SourceWeb}
	e.lee = domain.Actor{UserID: storetest.AddUser(t, db, "lee", "user"), Role: domain.RoleUser, Source: domain.SourceAPI}
	e.svc = e.newService()
	return e
}

func (e *env) newService() *Service {
	s := New(Config{
		DB: e.db, DataDir: e.dir, Mu: &sync.RWMutex{},
		ViewURL: func(p string) string { return "http://10.0.0.8:8765/" + p + "/" },
		Now:     func() time.Time { return e.now },
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return s
}

func parts(files map[string]string) Source {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	i := 0
	return Source{Parts: func() (string, io.Reader, error) {
		if i >= len(names) {
			return "", nil, io.EOF
		}
		n := names[i]
		i++
		return n, strings.NewReader(files[n]), nil
	}}
}

func (e *env) upload(a domain.Actor, files map[string]string) domain.UploadAnalysis {
	e.t.Helper()
	u, err := e.svc.CreateUpload(ctx, a, parts(files))
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

func (e *env) publish(a domain.Actor, path string, files map[string]string, overwrite bool) (domain.PublishResult, error) {
	e.t.Helper()
	u := e.upload(a, files)
	return e.svc.Publish(ctx, a, PublishCommand{UploadID: u.UploadID, Path: path, Overwrite: overwrite})
}

func (e *env) mustPublish(a domain.Actor, path, body string) domain.PublishResult {
	e.t.Helper()
	r, err := e.publish(a, path, map[string]string{"index.html": body}, true)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) site(p string) string {
	b, err := os.ReadFile(filepath.Join(e.dir, "sites", filepath.FromSlash(p)))
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func code(err error) domain.ErrorCode {
	var ae *domain.AppError
	if errors.As(err, &ae) {
		return ae.Code
	}
	if err == nil {
		return ""
	}
	return "other:" + domain.ErrorCode(err.Error())
}

func wantCode(t *testing.T, err error, c domain.ErrorCode) {
	t.Helper()
	if code(err) != c {
		t.Fatalf("err = %v; want %s", err, c)
	}
}

func (e *env) pageID(path string) int64 {
	var id int64
	if err := e.db.QueryRow(`SELECT id FROM nodes WHERE path = ?`, path).Scan(&id); err != nil {
		e.t.Fatalf("pageID(%s): %v", path, err)
	}
	return id
}

func (e *env) count(q string, args ...any) int {
	var n int
	if err := e.db.QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestCheckPathStatuses(t *testing.T) {
	e := newEnv(t)
	r := e.mustPublish(e.wang, "em/q4", "<title>Q4</title>")
	cases := []struct {
		a      domain.Actor
		path   string
		status domain.PathStatus
	}{
		{e.wang, "em/new", domain.PathFree},
		{e.wang, "em/q4", domain.PathMine},
		{e.lee, "em/q4", domain.PathTaken},
		{e.admin, "em/q4", domain.PathAdminOverride},
		{e.wang, "em", domain.PathFolder},
		{e.wang, "em/q4/x", domain.PathUnderPage},
		{e.wang, "Bad Path", domain.PathInvalid},
		{e.wang, "a/b/c/d/e", domain.PathInvalid},
	}
	for _, c := range cases {
		got, err := e.svc.CheckPath(ctx, c.a, c.path)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != c.status || got.Message == "" {
			t.Errorf("CheckPath(%s) = %+v; want %s", c.path, got, c.status)
		}
	}
	got, _ := e.svc.CheckPath(ctx, e.lee, "em/q4")
	if got.Owner == nil || got.Owner.ID != e.wang.UserID || got.Revision == nil || *got.Revision != r.Revision || got.URL != "http://10.0.0.8:8765/em/q4/" {
		t.Fatalf("taken details = %+v", got)
	}
	got, _ = e.svc.CheckPath(ctx, e.wang, "em/new")
	if got.Owner != nil || got.Revision != nil || got.URL != "http://10.0.0.8:8765/em/new/" {
		t.Fatalf("free details = %+v", got)
	}
}

func TestPublishCreatesPageAndAncestors(t *testing.T) {
	e := newEnv(t)
	u := e.upload(e.wang, map[string]string{"index.html": "<title> 報告 </title>", "img/a.png": "P"})
	r, err := e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: u.UploadID, Path: "team/em/q4"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Result != domain.ResultCreated || r.Title != "報告" || r.Entry != "index.html" || r.URL != "http://10.0.0.8:8765/team/em/q4/" || r.Revision <= 0 {
		t.Fatalf("result = %+v", r)
	}
	if e.site("team/em/q4/img/a.png") != "P" {
		t.Fatal("file missing")
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE kind='folder' AND path IN ('team','team/em') AND created_by = ?`, e.wang.UserID); n != 2 {
		t.Fatalf("ancestor folders = %d", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action='publish' AND target='team/em/q4'`); n != 1 {
		t.Fatalf("audit = %d", n)
	}
	if n := e.count(`SELECT count(*) FROM fs_operations`); n != 0 {
		t.Fatalf("fs_operations left = %d", n)
	}
	// Upload is single-use.
	_, err = e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: u.UploadID, Path: "other"})
	wantCode(t, err, domain.CodeNotFound)
	// Title falls back to the last path segment.
	r2 := e.mustPublish(e.wang, "notitle", "<p>x</p>")
	if r2.Title != "notitle" {
		t.Fatalf("fallback title = %q", r2.Title)
	}
	assertNoLeftovers(t, e)
}

func assertNoLeftovers(t *testing.T, e *env) {
	t.Helper()
	for _, d := range []string{"operations", "trash"} {
		ents, _ := os.ReadDir(filepath.Join(e.dir, d))
		if len(ents) != 0 {
			t.Fatalf("%s not empty: %v", d, ents)
		}
	}
}

func TestOverwriteRules(t *testing.T) {
	e := newEnv(t)
	first, err := e.publish(e.wang, "p", map[string]string{"index.html": "v1", "old.css": "o"}, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.publish(e.wang, "p", map[string]string{"index.html": "v2"}, false)
	wantCode(t, err, domain.CodeOverwriteRequired)
	var ae *domain.AppError
	errors.As(err, &ae)
	if ae.Status != domain.PathMine {
		t.Fatalf("status = %s", ae.Status)
	}
	r, err := e.publish(e.wang, "p", map[string]string{"index.html": "v2"}, true)
	if err != nil || r.Result != domain.ResultOverwritten || r.Revision <= first.Revision {
		t.Fatalf("overwrite = %+v %v", r, err)
	}
	if e.site("p/index.html") != "v2" || e.site("p/old.css") != "<missing>" {
		t.Fatal("content not fully replaced")
	}
	_, err = e.publish(e.lee, "p", map[string]string{"index.html": "x"}, true)
	wantCode(t, err, domain.CodePathConflict)
	// Admin overwrite keeps the owner.
	if _, err := e.publish(e.admin, "p", map[string]string{"index.html": "admin"}, true); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM page_details WHERE owner_id = ?`, e.wang.UserID); n != 1 {
		t.Fatal("owner changed")
	}
	assertNoLeftovers(t, e)
}

func TestPublishBlockedPaths(t *testing.T) {
	e := newEnv(t)
	e.mustPublish(e.wang, "em/q4", "x")
	for _, p := range []string{"em", "em/q4/sub"} {
		_, err := e.publish(e.wang, p, map[string]string{"index.html": "x"}, true)
		wantCode(t, err, domain.CodePathConflict)
	}
	_, err := e.publish(e.wang, "Bad", map[string]string{"index.html": "x"}, true)
	wantCode(t, err, domain.CodeInvalidPath)
}

func TestExpectedRevision(t *testing.T) {
	e := newEnv(t)
	r := e.mustPublish(e.wang, "p", "v1")
	stale := r.Revision - 1
	u := e.upload(e.wang, map[string]string{"index.html": "v2"})
	_, err := e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: u.UploadID, Path: "p", Overwrite: true, ExpectedRevision: &stale})
	wantCode(t, err, domain.CodeRevisionConflict)
	_, err = e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: u.UploadID, Path: "p", Overwrite: true, ExpectedRevision: &r.Revision})
	if err != nil {
		t.Fatal(err)
	}
	// Delete and recreate: the stale form revision must not match the new page.
	cur := e.svc.mustRevision(t, "p")
	if err := e.svc.DeletePage(ctx, e.wang, e.pageID("p"), &cur); err != nil {
		t.Fatal(err)
	}
	r3 := e.mustPublish(e.wang, "p", "v3")
	if r3.Revision <= cur {
		t.Fatalf("revision reused: %d <= %d", r3.Revision, cur)
	}
	u = e.upload(e.wang, map[string]string{"index.html": "v4"})
	_, err = e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: u.UploadID, Path: "p", Overwrite: true, ExpectedRevision: &cur})
	wantCode(t, err, domain.CodeRevisionConflict)
	// Expected a page but the path is free now.
	if err := e.svc.DeletePage(ctx, e.wang, e.pageID("p"), nil); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: u.UploadID, Path: "p", Overwrite: true, ExpectedRevision: &r3.Revision})
	wantCode(t, err, domain.CodeRevisionConflict)
}

func (s *Service) mustRevision(t *testing.T, path string) int64 {
	t.Helper()
	var rev int64
	if err := s.db.QueryRow(`SELECT d.revision FROM nodes n JOIN page_details d ON d.node_id=n.id WHERE n.path=?`, path).Scan(&rev); err != nil {
		t.Fatal(err)
	}
	return rev
}

func TestUploadOwnershipExpiryAndQuota(t *testing.T) {
	e := newEnv(t)
	u := e.upload(e.wang, map[string]string{"index.html": "x"})
	_, err := e.svc.Publish(ctx, e.lee, PublishCommand{UploadID: u.UploadID, Path: "p"})
	wantCode(t, err, domain.CodeNotFound)
	_, err = e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: "nope", Path: "p"})
	wantCode(t, err, domain.CodeNotFound)
	if !u.ExpiresAt.Equal(e.now.Add(time.Hour)) {
		t.Fatalf("expires = %v", u.ExpiresAt)
	}
	e.now = e.now.Add(61 * time.Minute)
	_, err = e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: u.UploadID, Path: "p"})
	wantCode(t, err, domain.CodeUploadExpired)

	e.upload(e.lee, map[string]string{"index.html": "1"})
	e.upload(e.lee, map[string]string{"index.html": "2"})
	e.upload(e.lee, map[string]string{"index.html": "3"})
	_, err = e.svc.CreateUpload(ctx, e.lee, parts(map[string]string{"index.html": "4"}))
	wantCode(t, err, domain.CodeUploadQuotaExceeded)
	ents, _ := os.ReadDir(filepath.Join(e.dir, "tmp"))
	if len(ents) != 4 { // wang's expired one + lee's three
		t.Fatalf("tmp entries = %d", len(ents))
	}
}

func TestInactiveActorsRejected(t *testing.T) {
	e := newEnv(t)
	u := e.upload(e.wang, map[string]string{"index.html": "x"})
	e.db.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, e.wang.UserID)
	_, err := e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: u.UploadID, Path: "p"})
	wantCode(t, err, domain.CodeUnauthorized)
	e.db.Exec(`UPDATE users SET disabled = 0, must_change_password = 1 WHERE id = ?`, e.wang.UserID)
	_, err = e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: u.UploadID, Path: "p"})
	wantCode(t, err, domain.CodeForbidden)
	// A stale admin role in the actor is not trusted.
	e.db.Exec(`UPDATE users SET must_change_password = 0 WHERE id = ?`, e.wang.UserID)
	e.mustPublish(e.lee, "lees", "x")
	fake := e.wang
	fake.Role = domain.RoleAdmin
	_, err = e.publish(fake, "lees", map[string]string{"index.html": "pwn"}, true)
	wantCode(t, err, domain.CodePathConflict)
}

func TestConcurrentPublishSamePath(t *testing.T) {
	e := newEnv(t)
	ua := e.upload(e.wang, map[string]string{"index.html": "wang"})
	ub := e.upload(e.lee, map[string]string{"index.html": "lee"})
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, c := range []struct {
		a domain.Actor
		u string
	}{{e.wang, ua.UploadID}, {e.lee, ub.UploadID}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = e.svc.Publish(ctx, c.a, PublishCommand{UploadID: c.u, Path: "race", Overwrite: true})
		}()
	}
	wg.Wait()
	ok, conflict := 0, 0
	for _, err := range errs {
		switch code(err) {
		case "":
			ok++
		case domain.CodePathConflict:
			conflict++
		default:
			t.Fatalf("unexpected %v", err)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("ok=%d conflict=%d", ok, conflict)
	}
}

func TestStrayDirectoryAtFreeTargetRefused(t *testing.T) {
	e := newEnv(t)
	os.MkdirAll(filepath.Join(e.dir, "sites", "stray"), 0o700)
	os.WriteFile(filepath.Join(e.dir, "sites", "stray", "keep.txt"), []byte("k"), 0o600)
	_, err := e.publish(e.wang, "stray", map[string]string{"index.html": "x"}, false)
	if err == nil {
		t.Fatal("published over stray directory")
	}
	if e.site("stray/keep.txt") != "k" || e.count(`SELECT count(*) FROM nodes WHERE path='stray'`) != 0 {
		t.Fatal("stray dir touched or node created")
	}
	assertNoLeftovers(t, e)
}

func TestEntrySelection(t *testing.T) {
	e := newEnv(t)
	u := e.upload(e.wang, map[string]string{"a.html": "<title>A</title>", "b.html": "<title>B</title>"})
	if len(u.Candidates) != 2 || u.SelectedEntry != "" {
		t.Fatalf("analysis = %+v", u)
	}
	_, err := e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: u.UploadID, Path: "p"})
	wantCode(t, err, domain.CodeEntryRequired)
	r, err := e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: u.UploadID, Path: "p", Entry: "b.html"})
	if err != nil || r.Entry != "b.html" || r.Title != "B" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestPublishDirect(t *testing.T) {
	e := newEnv(t)
	r, err := e.svc.PublishDirect(ctx, e.lee, parts(map[string]string{"index.html": "<title>D</title>"}), PublishCommand{Path: "api/d"})
	if err != nil || r.Result != domain.ResultCreated || r.Title != "D" {
		t.Fatalf("%+v %v", r, err)
	}
	_, err = e.svc.PublishDirect(ctx, e.lee, parts(map[string]string{"a.html": "", "b.html": ""}), PublishCommand{Path: "api/e"})
	wantCode(t, err, domain.CodeEntryRequired)
	_, err = e.svc.PublishDirect(ctx, e.wang, parts(map[string]string{"index.html": "x"}), PublishCommand{Path: "api/d", Overwrite: true})
	wantCode(t, err, domain.CodePathConflict)
	if ents, _ := os.ReadDir(filepath.Join(e.dir, "tmp")); len(ents) != 0 {
		t.Fatalf("tmp left: %v", ents)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE source='api' AND action='publish'`); n != 1 {
		t.Fatalf("api audit = %d", n)
	}
}

func TestDeletePage(t *testing.T) {
	e := newEnv(t)
	e.mustPublish(e.wang, "em/p", "x")
	id := e.pageID("em/p")
	wantCode(t, e.svc.DeletePage(ctx, e.lee, id, nil), domain.CodeForbidden)
	stale := int64(0)
	wantCode(t, e.svc.DeletePage(ctx, e.wang, id, &stale), domain.CodeRevisionConflict)
	if err := e.svc.DeletePage(ctx, e.wang, id, nil); err != nil {
		t.Fatal(err)
	}
	if e.site("em/p/index.html") != "<missing>" || e.count(`SELECT count(*) FROM nodes WHERE path='em/p'`) != 0 {
		t.Fatal("not deleted")
	}
	// Folder em remains; path is immediately reusable by anyone.
	if e.count(`SELECT count(*) FROM nodes WHERE path='em'`) != 1 {
		t.Fatal("folder removed")
	}
	e.mustPublish(e.lee, "em/p", "lee")
	wantCode(t, e.svc.DeletePage(ctx, e.wang, e.pageID("em"), nil), domain.CodeNotFound) // a folder is not a page
	if err := e.svc.DeletePage(ctx, e.admin, e.pageID("em/p"), nil); err != nil {
		t.Fatal(err)
	}
	assertNoLeftovers(t, e)
}

func TestFolders(t *testing.T) {
	e := newEnv(t)
	f, err := e.svc.CreateFolder(ctx, e.wang, "a/b")
	if err != nil || f.Path != "a/b" {
		t.Fatalf("%+v %v", f, err)
	}
	if st, err := os.Stat(filepath.Join(e.dir, "sites", "a", "b")); err != nil || !st.IsDir() {
		t.Fatal("folder dir missing")
	}
	_, err = e.svc.CreateFolder(ctx, e.wang, "a/b")
	wantCode(t, err, domain.CodePathConflict)
	e.mustPublish(e.wang, "a/b/p1", "1")
	e.mustPublish(e.lee, "a/p2", "2")
	_, err = e.svc.CreateFolder(ctx, e.wang, "a/p2/x")
	wantCode(t, err, domain.CodePathConflict)

	_, err = e.svc.PreviewDeleteFolder(ctx, e.wang, e.pageID("a"))
	wantCode(t, err, domain.CodeForbidden)
	prev, err := e.svc.PreviewDeleteFolder(ctx, e.admin, e.pageID("a"))
	if err != nil || len(prev.Pages) != 2 || prev.Folders != 1 || prev.Fingerprint == "" {
		t.Fatalf("preview = %+v %v", prev, err)
	}
	e.mustPublish(e.wang, "a/b/p3", "3") // subtree changes after the preview
	wantCode(t, e.svc.DeleteFolder(ctx, e.admin, e.pageID("a"), prev.Fingerprint), domain.CodeRevisionConflict)
	prev, _ = e.svc.PreviewDeleteFolder(ctx, e.admin, e.pageID("a"))
	if err := e.svc.DeleteFolder(ctx, e.admin, e.pageID("a"), prev.Fingerprint); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM nodes`) != 0 || e.count(`SELECT count(*) FROM page_details`) != 0 {
		t.Fatal("subtree rows left")
	}
	if _, err := os.Stat(filepath.Join(e.dir, "sites", "a")); !os.IsNotExist(err) {
		t.Fatal("folder dir left")
	}
	// Empty folder delete.
	e.svc.CreateFolder(ctx, e.wang, "empty")
	prev, _ = e.svc.PreviewDeleteFolder(ctx, e.admin, e.pageID("empty"))
	if err := e.svc.DeleteFolder(ctx, e.admin, e.pageID("empty"), prev.Fingerprint); err != nil {
		t.Fatal(err)
	}
	assertNoLeftovers(t, e)
}

func TestTransferPages(t *testing.T) {
	e := newEnv(t)
	e.mustPublish(e.wang, "p1", "1")
	e.mustPublish(e.wang, "p2", "2")
	wantCode(t, e.svc.TransferPages(ctx, e.wang, TransferCommand{PageIDs: []int64{e.pageID("p1")}, ToUserID: e.lee.UserID}), domain.CodeForbidden)
	if err := e.svc.TransferPages(ctx, e.admin, TransferCommand{PageIDs: []int64{e.pageID("p1")}, ToUserID: e.lee.UserID}); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM page_details WHERE owner_id = ?`, e.lee.UserID) != 1 {
		t.Fatal("single transfer failed")
	}
	if err := e.svc.TransferPages(ctx, e.admin, TransferCommand{FromUserID: e.wang.UserID, ToUserID: e.lee.UserID}); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM page_details WHERE owner_id = ?`, e.lee.UserID) != 2 {
		t.Fatal("bulk transfer failed")
	}
	e.db.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, e.wang.UserID)
	wantCode(t, e.svc.TransferPages(ctx, e.admin, TransferCommand{FromUserID: e.lee.UserID, ToUserID: e.wang.UserID}), domain.CodeInvalidRequest)
}

func TestListMyPages(t *testing.T) {
	e := newEnv(t)
	e.mustPublish(e.wang, "a", "<title>A</title>")
	e.mustPublish(e.wang, "b", "<title>B</title>")
	e.mustPublish(e.lee, "c", "x")
	pages, err := e.svc.ListMyPages(ctx, e.wang, 50, 0)
	if err != nil || len(pages) != 2 || pages[0].URL == "" {
		t.Fatalf("%+v %v", pages, err)
	}
	page1, _ := e.svc.ListMyPages(ctx, e.wang, 1, 0)
	page2, _ := e.svc.ListMyPages(ctx, e.wang, 1, page1[0].ID)
	if len(page1) != 1 || len(page2) != 1 || page1[0].ID == page2[0].ID {
		t.Fatalf("pagination %+v %+v", page1, page2)
	}
}
