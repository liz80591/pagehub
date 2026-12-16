package content

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/traditionalchinese"

	"pagehub/internal/domain"
)

type zipEntry struct {
	name    string
	body    string
	mode    os.FileMode // 0 = regular 0644
	nonUTF8 bool
	flags   uint16
}

func buildZip(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate, NonUTF8: e.nonUTF8, Flags: e.flags}
		if e.mode != 0 {
			h.SetMode(e.mode)
		} else if strings.HasSuffix(e.name, "/") {
			h.SetMode(os.ModeDir | 0o755)
		} else {
			h.SetMode(0o644)
		}
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// prepSingle writes data as an upload file named name and runs PrepareSingle.
func prepSingle(t *testing.T, name string, data []byte, lim Limits) (*Prepared, string, error) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "upload")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dst := filepath.Join(dir, "out")
	p, err := PrepareSingle(dst, name, f, int64(len(data)), lim)
	return p, dst, err
}

func wantCode(t *testing.T, err error, code domain.ErrorCode) {
	t.Helper()
	if !isCode(err, code) {
		t.Fatalf("err = %v; want %s", err, code)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPrepareSingleHTML(t *testing.T) {
	html := "<html><head><title>  Q4 &amp;\n 分析  </title></head><body>hi</body></html>"
	p, dst, err := prepSingle(t, "Report.HTML", []byte(html), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dst, "index.html")); got != html {
		t.Fatalf("index.html = %q", got)
	}
	if p.SelectedEntry != "index.html" || p.Title != "Q4 & 分析" || p.FileCount != 1 || p.SizeBytes != int64(len(html)) {
		t.Fatalf("prepared = %+v", p)
	}
	for path, want := range map[string]os.FileMode{dst: 0o700, filepath.Join(dst, "index.html"): 0o600} {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != want {
			t.Errorf("%s perm = %o; want %o", path, st.Mode().Perm(), want)
		}
	}
}

func TestPrepareSingleRejectsOtherTypes(t *testing.T) {
	_, dst, err := prepSingle(t, "notes.txt", []byte("hello"), DefaultLimits())
	wantCode(t, err, domain.CodeInvalidRequest)
	if _, statErr := os.Stat(dst); !os.IsNotExist(statErr) {
		t.Fatalf("dst left behind: %v", statErr)
	}
}

func TestPrepareSingleRejectsRawTooLarge(t *testing.T) {
	lim := DefaultLimits()
	lim.RawBytes = 10
	_, _, err := prepSingle(t, "a.html", []byte("<html>01234567890</html>"), lim)
	wantCode(t, err, domain.CodeUploadTooLarge)
}

func TestPrepareZipStripsSingleTopFolder(t *testing.T) {
	z := buildZip(t,
		zipEntry{name: "report/"},
		zipEntry{name: "report/index.html", body: "<title>R</title>"},
		zipEntry{name: "report/img/a.png", body: "png"},
		zipEntry{name: "__MACOSX/report/._index.html", body: "junk"},
		zipEntry{name: "report/.DS_Store", body: "junk"},
	)
	p, dst, err := prepSingle(t, "report.zip", z, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if p.StrippedPrefix != "report" || p.SelectedEntry != "index.html" || p.Title != "R" || p.FileCount != 2 || p.IgnoredCount != 2 {
		t.Fatalf("prepared = %+v", p)
	}
	if got := readFile(t, filepath.Join(dst, "img", "a.png")); got != "png" {
		t.Fatalf("a.png = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "__MACOSX")); !os.IsNotExist(err) {
		t.Fatal("junk extracted")
	}
	st, _ := os.Stat(filepath.Join(dst, "img"))
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("img perm = %o", st.Mode().Perm())
	}
}

func TestPrepareZipSingleRootHTMLIsEntry(t *testing.T) {
	z := buildZip(t, zipEntry{name: "main.html", body: "<title>M</title>"}, zipEntry{name: "sub/x.html", body: ""})
	p, _, err := prepSingle(t, "a.zip", z, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if p.SelectedEntry != "main.html" || p.Title != "M" || len(p.Candidates) != 0 {
		t.Fatalf("prepared = %+v", p)
	}
}

func TestPrepareZipNeedsEntryChoice(t *testing.T) {
	nfdName := "e\u0301.html"
	z := buildZip(t,
		zipEntry{name: "a.html", body: "<title>分析 A</title>"},
		zipEntry{name: nfdName, body: "<title>E</title>"},
		zipEntry{name: "d/b.html", body: "no title"},
	)
	p, _, err := prepSingle(t, "a.zip", z, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if p.SelectedEntry != "" {
		t.Fatalf("selected = %q", p.SelectedEntry)
	}
	want := []domain.Candidate{{Path: "a.html", Title: "分析 A"}, {Path: "d/b.html", Title: ""}, {Path: "\u00e9.html", Title: "E"}}
	if len(p.Candidates) != len(want) {
		t.Fatalf("candidates = %+v", p.Candidates)
	}
	for i := range want {
		if p.Candidates[i] != want[i] {
			t.Fatalf("candidates = %+v; want %+v", p.Candidates, want)
		}
	}
	_, _, err = p.ChooseEntry("")
	wantCode(t, err, domain.CodeEntryRequired)
	var ae *domain.AppError
	errors.As(err, &ae)
	if len(ae.Candidates) != 3 {
		t.Fatalf("entry_required candidates = %+v", ae.Candidates)
	}
	if e, title, err := p.ChooseEntry(nfdName); err != nil || e != "\u00e9.html" || title != "E" {
		t.Fatalf("ChooseEntry(NFD) = %q %q %v", e, title, err)
	}
	_, _, err = p.ChooseEntry("missing.html")
	wantCode(t, err, domain.CodeInvalidEntry)
	_, _, err = p.ChooseEntry("../a.html")
	wantCode(t, err, domain.CodeInvalidEntry)
}

func TestPrepareZipRejectsUnsafe(t *testing.T) {
	cases := map[string][]zipEntry{
		"slip":          {{name: "../evil.html", body: "x"}},
		"deep slip":     {{name: "a/../../evil.html", body: "x"}},
		"absolute":      {{name: "/etc/x.html", body: "x"}},
		"windows drive": {{name: "C:/x.html", body: "x"}},
		"backslash":     {{name: "a\\..\\x.html", body: "x"}},
		"symlink":       {{name: "index.html", body: "x"}, {name: "link", body: "/etc/passwd", mode: os.ModeSymlink | 0o777}},
		"duplicate":     {{name: "index.html", body: "a"}, {name: "index.html", body: "b"}},
		"case clash":    {{name: "index.html", body: "a"}, {name: "Index.html", body: "b"}},
		"nfc clash":     {{name: "\u00e9.html", body: "a"}, {name: "e\u0301.html", body: "b"}},
		"file vs dir":   {{name: "index.html", body: "a"}, {name: "a", body: "f"}, {name: "a/b.html", body: "b"}},
		"hidden":        {{name: "index.html", body: "a"}, {name: ".env", body: "SECRET=1"}},
		"hidden dir":    {{name: "index.html", body: "a"}, {name: ".git/config", body: "x"}},
		"encrypted":     {{name: "index.html", body: "a", flags: 0x1}},
		"bad encoding":  {{name: "\xff\xfe\xfd.html", body: "a", nonUTF8: true}},
		"flagged bad":   {{name: "index.html", body: "a"}, {name: "\xff\xfe.html", body: "a"}},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			z := buildZip(t, entries...)
			if name == "flagged bad" {
				// set the UTF-8 flag on the second (invalid) name: general purpose flags live at +8 in the central dir header
				i := bytes.LastIndex(z, []byte("PK\x01\x02"))
				z[i+9] |= 0x08
			}
			_, dst, err := prepSingle(t, "a.zip", z, DefaultLimits())
			wantCode(t, err, domain.CodeUnsafeArchive)
			if _, statErr := os.Stat(dst); !os.IsNotExist(statErr) {
				t.Fatalf("dst left behind")
			}
		})
	}
}

func TestPrepareZipBig5Names(t *testing.T) {
	big5, err := traditionalchinese.Big5.NewEncoder().String("報告.html")
	if err != nil {
		t.Fatal(err)
	}
	z := buildZip(t,
		zipEntry{name: big5, body: "<title>B</title>", nonUTF8: true},
		zipEntry{name: "圖/a.png", body: "p", nonUTF8: true}, // UTF-8 bytes without the flag (macOS)
	)
	p, dst, err := prepSingle(t, "a.zip", z, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if p.Big5ConvertedCount != 1 || p.SelectedEntry != "報告.html" {
		t.Fatalf("prepared = %+v", p)
	}
	if got := readFile(t, filepath.Join(dst, "圖", "a.png")); got != "p" {
		t.Fatal(got)
	}
}

func TestPrepareZipExpandedLimits(t *testing.T) {
	lim := DefaultLimits()
	lim.ExpandedBytes = 1 << 20
	z := buildZip(t, zipEntry{name: "index.html", body: strings.Repeat("0", 2<<20)})
	_, dst, err := prepSingle(t, "bomb.zip", z, lim)
	wantCode(t, err, domain.CodeExpandedLimitExceeded)
	if _, statErr := os.Stat(dst); !os.IsNotExist(statErr) {
		t.Fatal("dst left behind")
	}

	lim = DefaultLimits()
	lim.Files = 2
	z = buildZip(t, zipEntry{name: "index.html"}, zipEntry{name: "a"}, zipEntry{name: "b"})
	_, _, err = prepSingle(t, "many.zip", z, lim)
	wantCode(t, err, domain.CodeExpandedLimitExceeded)

	lim = DefaultLimits()
	lim.DirEntries = 2
	z = buildZip(t, zipEntry{name: "index.html"}, zipEntry{name: "a/"}, zipEntry{name: "b/"}, zipEntry{name: "c/d/"})
	_, _, err = prepSingle(t, "dirs.zip", z, lim)
	wantCode(t, err, domain.CodeExpandedLimitExceeded)
}

// A local header that lies about the size must still be bounded by real bytes.
func TestPrepareZipForgedSizeHeader(t *testing.T) {
	lim := DefaultLimits()
	lim.ExpandedBytes = 1 << 20
	z := buildZip(t, zipEntry{name: "index.html", body: strings.Repeat("A", 3<<20)})
	// Rewrite the central directory's uncompressed size (offset 24) to 10 bytes.
	i := bytes.LastIndex(z, []byte("PK\x01\x02"))
	z[i+24], z[i+25], z[i+26], z[i+27] = 10, 0, 0, 0
	_, _, err := prepSingle(t, "lie.zip", z, lim)
	if err == nil {
		t.Fatal("forged size accepted")
	}
	if !isCode(err, domain.CodeExpandedLimitExceeded) && !isCode(err, domain.CodeUnsafeArchive) {
		t.Fatalf("err = %v", err)
	}
}

func TestPrepareNoHTML(t *testing.T) {
	z := buildZip(t, zipEntry{name: "a.css", body: "x"})
	_, _, err := prepSingle(t, "a.zip", z, DefaultLimits())
	wantCode(t, err, domain.CodeNoHTML)
}

func TestPrepareTitleTruncated(t *testing.T) {
	long := strings.Repeat("字", 250)
	p, _, err := prepSingle(t, "a.html", []byte("<title>"+long+"</title>"), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(p.Title)); n != 200 {
		t.Fatalf("title runes = %d", n)
	}
}

type memPart struct{ name, body string }

func partsIter(parts []memPart) func() (string, io.Reader, error) {
	i := 0
	return func() (string, io.Reader, error) {
		if i >= len(parts) {
			return "", nil, io.EOF
		}
		p := parts[i]
		i++
		return p.name, strings.NewReader(p.body), nil
	}
}

func TestPrepareFilesKeepsRelativePaths(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "out")
	p, err := PrepareFiles(dst, partsIter([]memPart{
		{"site/index.html", "<title>S</title>"},
		{"site/detail/sales.html", "x"},
	}), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if p.StrippedPrefix != "" || p.SelectedEntry != "" || len(p.Candidates) != 2 {
		t.Fatalf("prepared = %+v", p)
	}
	if got := readFile(t, filepath.Join(dst, "site", "detail", "sales.html")); got != "x" {
		t.Fatal(got)
	}
}

func TestPrepareFilesLimitsAndSafety(t *testing.T) {
	lim := DefaultLimits()
	lim.RawBytes = 5
	_, err := PrepareFiles(filepath.Join(t.TempDir(), "o"), partsIter([]memPart{{"index.html", "123"}, {"b.html", "456"}}), lim)
	wantCode(t, err, domain.CodeUploadTooLarge)

	_, err = PrepareFiles(filepath.Join(t.TempDir(), "o"), partsIter([]memPart{{"../x.html", "1"}}), DefaultLimits())
	wantCode(t, err, domain.CodeUnsafeArchive)

	_, err = PrepareFiles(filepath.Join(t.TempDir(), "o"), partsIter([]memPart{{"index.html", "1"}, {"Index.html", "2"}}), DefaultLimits())
	wantCode(t, err, domain.CodeUnsafeArchive)

	_, err = PrepareFiles(filepath.Join(t.TempDir(), "o"), partsIter(nil), DefaultLimits())
	wantCode(t, err, domain.CodeNoHTML)
}

func TestPrepareRefusesLowDiskSpace(t *testing.T) {
	old := freeBytes
	freeBytes = func(string) (uint64, error) { return 10 << 20, nil }
	defer func() { freeBytes = old }()
	lim := DefaultLimits()
	lim.ReserveBytes = 1 << 30
	_, _, err := prepSingle(t, "a.html", []byte("<html></html>"), lim)
	wantCode(t, err, domain.CodeStorageUnavailable)
}

func TestPrepareFilesIgnoredPartsCountTowardRaw(t *testing.T) {
	lim := DefaultLimits()
	lim.RawBytes = 10
	_, err := PrepareFiles(filepath.Join(t.TempDir(), "o"), partsIter([]memPart{{".DS_Store", strings.Repeat("x", 100)}, {"index.html", "1"}}), lim)
	wantCode(t, err, domain.CodeUploadTooLarge)
}

func TestPrepareUnicodeCaseFoldCollisions(t *testing.T) {
	for _, pair := range [][2]string{{"σ.html", "ς.html"}, {"s.html", "ſ.html"}, {"dir/a.html", "DİR/b.html"}} {
		_, err := PrepareFiles(filepath.Join(t.TempDir(), "o"), partsIter([]memPart{{pair[0], "1"}, {pair[1], "2"}}), DefaultLimits())
		if pair[0] == "dir/a.html" {
			continue // dotted capital I folds differently; only checks no panic
		}
		wantCode(t, err, domain.CodeUnsafeArchive)
	}
}

func TestPrepareBig5DuplicateMapping(t *testing.T) {
	// A2 CC and A4 51 both decode to 十; the encoder prefers A4 51.
	z := buildZip(t, zipEntry{name: "\xa2\xcc.html", body: "<title>T</title>", nonUTF8: true})
	p, _, err := prepSingle(t, "a.zip", z, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if p.SelectedEntry != "十.html" || p.Big5ConvertedCount != 1 {
		t.Fatalf("prepared = %+v", p)
	}
}
