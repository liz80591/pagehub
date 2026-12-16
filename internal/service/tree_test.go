package service

import (
	"testing"

	"pagehub/internal/domain"
)

func TestTreeOrderAndCounts(t *testing.T) {
	e := newEnv(t)
	e.mustPublish(e.wang, "em/import-status", "<title>搬家</title>")
	e.mustPublish(e.lee, "em/permission", "x")
	e.mustPublish(e.wang, "em-2", "x")
	if _, err := e.svc.CreateFolder(ctx, e.admin, "mkt/2026-h2"); err != nil {
		t.Fatal(err)
	}
	nodes, err := e.svc.Tree(ctx, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range nodes {
		got = append(got, n.Path)
	}
	want := []string{"em", "em/import-status", "em/permission", "em-2", "mkt", "mkt/2026-h2"}
	if len(got) != len(want) {
		t.Fatalf("paths = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
	em, page, mkt, h2 := nodes[0], nodes[1], nodes[4], nodes[5]
	if em.Kind != "folder" || em.Pages != 2 || em.Empty || em.Depth != 0 || em.Name != "em" {
		t.Errorf("em = %+v", em)
	}
	if page.Kind != "page" || page.Depth != 1 || page.Name != "import-status" || page.Title != "搬家" || page.OwnerName == "" || page.SizeBytes == 0 || page.Revision == 0 || page.URL == "" {
		t.Errorf("page = %+v", page)
	}
	if mkt.Pages != 0 || mkt.Empty || !h2.Empty || h2.Pages != 0 {
		t.Errorf("mkt = %+v, h2 = %+v", mkt, h2)
	}
}

// Regular users see the structure (to pick a folder) but not page titles,
// sizes or revisions of pages they do not own.
func TestTreeHidesDetailsFromUsers(t *testing.T) {
	e := newEnv(t)
	e.mustPublish(e.lee, "em/secret", "<title>機密</title>")
	e.mustPublish(e.wang, "em/mine", "<title>我的</title>")
	nodes, err := e.svc.Tree(ctx, e.wang)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		switch n.Path {
		case "em/secret":
			if n.Title != "" || n.SizeBytes != 0 || n.Revision != 0 || n.URL != "" || n.OwnerName == "" || n.Mine {
				t.Errorf("leaked: %+v", n)
			}
		case "em/mine":
			if n.Title != "我的" || !n.Mine {
				t.Errorf("own page: %+v", n)
			}
		}
	}
}

func TestTreeOwnerDisabledFlag(t *testing.T) {
	e := newEnv(t)
	e.mustPublish(e.wang, "p", "x")
	e.db.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, e.wang.UserID)
	nodes, _ := e.svc.Tree(ctx, e.admin)
	if len(nodes) != 1 || !nodes[0].OwnerDisabled {
		t.Fatalf("nodes = %+v", nodes)
	}
}

func TestPageByPath(t *testing.T) {
	e := newEnv(t)
	e.mustPublish(e.wang, "em/q4", "<title>Q4</title>")
	p, err := e.svc.PageByPath(ctx, e.wang, "em/q4")
	if err != nil || p.Title != "Q4" || p.URL == "" {
		t.Fatalf("own: %+v %v", p, err)
	}
	if _, err := e.svc.PageByPath(ctx, e.admin, "em/q4"); err != nil {
		t.Fatalf("admin: %v", err)
	}
	_, err = e.svc.PageByPath(ctx, e.lee, "em/q4")
	wantCode(t, err, domain.CodeForbidden)
	_, err = e.svc.PageByPath(ctx, e.wang, "em")
	wantCode(t, err, domain.CodeNotFound)
	_, err = e.svc.PageByPath(ctx, e.wang, "Bad!")
	wantCode(t, err, domain.CodeNotFound)
}
