package service

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"pagehub/internal/domain"
)

// snapshot captures everything recovery must restore: nodes, page details,
// operation rows and every file under sites/.
func snapshot(t *testing.T, e *env) string {
	t.Helper()
	var b strings.Builder
	rows, err := e.db.Query(`SELECT n.path, n.kind, COALESCE(d.owner_id,0), COALESCE(d.title,''), COALESCE(d.revision,0), COALESCE(d.entry,'')
		FROM nodes n LEFT JOIN page_details d ON d.node_id = n.id ORDER BY n.path`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var p, k, title, entry string
		var owner, rev int64
		rows.Scan(&p, &k, &owner, &title, &rev, &entry)
		fmt.Fprintf(&b, "node %s %s owner=%d title=%q rev=%d entry=%s\n", p, k, owner, title, rev, entry)
	}
	rows.Close()
	fmt.Fprintf(&b, "ops=%d\n", e.count(`SELECT count(*) FROM fs_operations`))
	sites := filepath.Join(e.dir, "sites")
	var files []string
	filepath.WalkDir(sites, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == sites {
			return err
		}
		rel, _ := filepath.Rel(sites, p)
		if d.IsDir() {
			files = append(files, "dir "+rel)
		} else {
			body, _ := os.ReadFile(p)
			files = append(files, "file "+rel+"="+string(body))
		}
		return nil
	})
	sort.Strings(files)
	b.WriteString(strings.Join(files, "\n"))
	return b.String()
}

func assertClean(t *testing.T, e *env) {
	t.Helper()
	assertNoLeftovers(t, e)
	if n := e.count(`SELECT count(*) FROM fs_operations`); n != 0 {
		t.Fatalf("fs_operations rows left: %d", n)
	}
}

type scenario struct {
	name   string
	setup  func(e *env)
	run    func(e *env) error
	points []string
}

func scenarios() []scenario {
	var uploadID string
	return []scenario{
		{
			name: "publish new with ancestors",
			setup: func(e *env) {
				uploadID = e.upload(e.wang, map[string]string{"index.html": "new", "a/b.css": "css"}).UploadID
			},
			run: func(e *env) error {
				_, err := e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: uploadID, Path: "x/y/p"})
				return err
			},
			points: []string{"op-row", "move-new", "mkdir-ancestors", "move-target", "commit", "after-commit"},
		},
		{
			name: "overwrite",
			setup: func(e *env) {
				e.mustPublish(e.wang, "q", "<title>v1</title>")
				uploadID = e.upload(e.wang, map[string]string{"index.html": "<title>v2</title>", "extra.js": "x"}).UploadID
			},
			run: func(e *env) error {
				_, err := e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: uploadID, Path: "q", Overwrite: true})
				return err
			},
			points: []string{"op-row", "move-new", "move-old", "move-target", "commit", "after-commit"},
		},
		{
			name:   "delete page",
			setup:  func(e *env) { e.mustPublish(e.wang, "f/d", "doomed") },
			run:    func(e *env) error { return e.svc.DeletePage(ctx, e.wang, e.pageID("f/d"), nil) },
			points: []string{"op-row", "move-old", "commit", "after-commit"},
		},
		{
			name:   "create folder",
			setup:  func(e *env) {},
			run:    func(e *env) error { _, err := e.svc.CreateFolder(ctx, e.wang, "g/h/i"); return err },
			points: []string{"op-row", "mkdir-ancestors", "commit", "after-commit"},
		},
		{
			name: "delete folder",
			setup: func(e *env) {
				e.mustPublish(e.wang, "k/l/p1", "1")
				e.mustPublish(e.lee, "k/p2", "2")
			},
			run: func(e *env) error {
				pv, err := e.svc.PreviewDeleteFolder(ctx, e.admin, e.pageID("k"))
				if err != nil {
					return err
				}
				return e.svc.DeleteFolder(ctx, e.admin, e.pageID("k"), pv.Fingerprint)
			},
			points: []string{"op-row", "move-old", "commit", "after-commit"},
		},
	}
}

func hookAt(point string, err error) func(string) error {
	return func(step string) error {
		if step == point {
			return err
		}
		return nil
	}
}

// expectedAfter runs the scenario without faults in a fresh env.
func expectedAfter(t *testing.T, sc scenario) string {
	e := newEnv(t)
	sc.setup(e)
	if err := sc.run(e); err != nil {
		t.Fatalf("%s clean run: %v", sc.name, err)
	}
	return snapshot(t, e)
}

func TestCrashAtEveryBoundaryRecovers(t *testing.T) {
	for _, sc := range scenarios() {
		after := expectedAfter(t, sc)
		for _, pt := range sc.points {
			t.Run(sc.name+"/"+pt, func(t *testing.T) {
				e := newEnv(t)
				sc.setup(e)
				before := snapshot(t, e)
				e.svc.hook = hookAt(pt, errCrash)
				if err := sc.run(e); !errors.Is(err, errCrash) {
					t.Fatalf("run err = %v; want simulated crash", err)
				}
				// "Restart": a new Service over the same data dir.
				e.svc = e.newService()
				if err := e.svc.Recover(ctx); err != nil {
					t.Fatalf("Recover: %v", err)
				}
				want := before
				if pt == "after-commit" {
					want = after
				}
				if got := snapshot(t, e); got != want {
					t.Fatalf("state after recovery:\n%s\nwant:\n%s", got, want)
				}
				assertClean(t, e)
			})
		}
	}
}

func TestFailureAtEveryBoundaryRollsBack(t *testing.T) {
	for _, sc := range scenarios() {
		after := expectedAfter(t, sc)
		for _, pt := range sc.points {
			t.Run(sc.name+"/"+pt, func(t *testing.T) {
				e := newEnv(t)
				sc.setup(e)
				before := snapshot(t, e)
				e.svc.hook = hookAt(pt, errors.New("injected ENOSPC"))
				err := sc.run(e)
				want := before
				if pt == "after-commit" {
					want = after // cleanup problems never undo a committed change
					if err != nil {
						t.Fatalf("after-commit failure surfaced: %v", err)
					}
				} else if code(err) != domain.CodeInternal {
					t.Fatalf("run err = %v; want internal_error", err)
				}
				if got := snapshot(t, e); got != want {
					t.Fatalf("state:\n%s\nwant:\n%s", got, want)
				}
				assertClean(t, e)
				if err := e.svc.writable(); err != nil {
					t.Fatal("service broken after a clean rollback")
				}
			})
		}
	}
}

func TestCrashDuringRecoveryIsReentrant(t *testing.T) {
	cases := map[string][]string{
		"overwrite":                  {"rec-target-out", "rec-old-back", "rec-ancestors", "rec-cleanup"},
		"publish new with ancestors": {"rec-target-out", "rec-ancestors", "rec-cleanup"},
		"delete folder":              {"rec-old-back", "rec-cleanup"},
	}
	crashAt := map[string]string{"overwrite": "move-target", "publish new with ancestors": "move-target", "delete folder": "move-old"}
	for _, sc := range scenarios() {
		points, ok := cases[sc.name]
		if !ok {
			continue
		}
		for _, rp := range points {
			t.Run(sc.name+"/"+rp, func(t *testing.T) {
				e := newEnv(t)
				sc.setup(e)
				before := snapshot(t, e)
				e.svc.hook = hookAt(crashAt[sc.name], errCrash)
				if err := sc.run(e); !errors.Is(err, errCrash) {
					t.Fatal(err)
				}
				e.svc = e.newService()
				e.svc.hook = hookAt(rp, errCrash)
				if err := e.svc.Recover(ctx); !errors.Is(err, errCrash) {
					t.Fatalf("first Recover = %v; want crash at %s", err, rp)
				}
				e.svc = e.newService()
				if err := e.svc.Recover(ctx); err != nil {
					t.Fatalf("second Recover: %v", err)
				}
				if got := snapshot(t, e); got != before {
					t.Fatalf("state:\n%s\nwant:\n%s", got, before)
				}
				assertClean(t, e)
			})
		}
	}
}

func TestFailedRollbackMarksServiceBroken(t *testing.T) {
	sc := scenarios()[1] // overwrite
	e := newEnv(t)
	sc.setup(e)
	before := snapshot(t, e)
	var fatal error
	var mu sync.Mutex
	e.svc.cfg.OnFatal = func(err error) { mu.Lock(); fatal = err; mu.Unlock() }
	boom := errors.New("boom")
	e.svc.hook = func(step string) error {
		if step == "move-target" || step == "rec-old-back" {
			return boom
		}
		return nil
	}
	wantCode(t, sc.run(e), domain.CodeInternal)
	if fatal == nil {
		t.Fatal("OnFatal not called")
	}
	_, err := e.svc.CreateUpload(ctx, e.wang, parts(map[string]string{"index.html": "x"}))
	wantCode(t, err, domain.CodeStorageUnavailable)
	wantCode(t, e.svc.DeletePage(ctx, e.wang, e.pageID("q"), nil), domain.CodeStorageUnavailable)
	// Restart recovers.
	e.svc = e.newService()
	if err := e.svc.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if got := snapshot(t, e); got != before {
		t.Fatalf("state:\n%s\nwant:\n%s", got, before)
	}
}

func TestIllegalStateStopsRecovery(t *testing.T) {
	e := newEnv(t)
	e.mustPublish(e.wang, "p", "keep")
	// Claims an overwrite of "x" that had old content, but neither the old
	// content nor the target exists.
	e.db.Exec(`INSERT INTO fs_operations(id, kind, target_path, had_old, created_at) VALUES (77, 'publish', 'x', 1, 0)`)
	before := snapshot(t, e)
	err := e.svc.Recover(ctx)
	if err == nil || !strings.Contains(err.Error(), "77") || !strings.Contains(err.Error(), "manual inspection") {
		t.Fatalf("Recover = %v", err)
	}
	if got := snapshot(t, e); got != before {
		t.Fatal("illegal-state recovery changed data")
	}
}

func TestSweepRemovesOnlyGarbage(t *testing.T) {
	e := newEnv(t)
	keep := e.upload(e.wang, map[string]string{"index.html": "keep"})
	gone := e.upload(e.lee, map[string]string{"index.html": "gone"})
	e.db.Exec(`UPDATE uploads SET expires_at = 0 WHERE id = ?`, gone.UploadID)
	e.db.Exec(`INSERT INTO fs_operations(id, kind, target_path, had_old, created_at) VALUES (5, 'folder_create', 'z', 0, 0)`)
	for _, d := range []string{"operations/5", "operations/6", "trash/5", "trash/7", "tmp/orphan"} {
		os.MkdirAll(filepath.Join(e.dir, d), 0o700)
	}
	os.MkdirAll(filepath.Join(e.dir, "sites", "stray"), 0o700)
	if err := e.svc.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	for d, want := range map[string]bool{
		"operations/5": true, "trash/5": true, "operations/6": false, "trash/7": false, "tmp/orphan": false,
		"tmp/" + keep.UploadID: true, "tmp/" + gone.UploadID: false, "sites/stray": true,
	} {
		if ok, _ := exists(filepath.Join(e.dir, d)); ok != want {
			t.Errorf("%s exists=%v; want %v", d, ok, want)
		}
	}
	if e.count(`SELECT count(*) FROM uploads WHERE id = ?`, gone.UploadID) != 0 {
		t.Fatal("expired upload row kept")
	}
}
