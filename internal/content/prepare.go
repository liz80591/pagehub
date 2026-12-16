package content

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/cases"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/unicode/norm"

	"pagehub/internal/domain"
)

// Limits bounds one upload (§16.1). Sizes are bytes.
type Limits struct {
	RawBytes      int64  // uploaded bytes (single file, or sum of parts)
	ExpandedBytes int64  // bytes written after extraction
	Files         int    // regular files (also the zip entry cap)
	DirEntries    int    // directories
	CentralDir    int64  // zip central directory bytes
	ReserveBytes  uint64 // free space that must remain on the filesystem
}

// DefaultLimits are the design defaults: 50 MiB raw, 200 MiB expanded, 2,000
// files and directories, 4 MiB central directory, 1 GiB reserved.
func DefaultLimits() Limits {
	return Limits{RawBytes: 50 << 20, ExpandedBytes: 200 << 20, Files: 2000, DirEntries: 2000, CentralDir: 4 << 20, ReserveBytes: 1 << 30}
}

// Prepared is the analysis of content extracted into a private directory.
type Prepared struct {
	SizeBytes          int64              `json:"size_bytes"`
	FileCount          int                `json:"file_count"`
	IgnoredCount       int                `json:"ignored_count"`
	StrippedPrefix     string             `json:"stripped_prefix"`
	Big5ConvertedCount int                `json:"big5_converted_count"`
	Candidates         []domain.Candidate `json:"candidates"`
	SelectedEntry      string             `json:"selected_entry"`
	Title              string             `json:"title"`
	HTMLTitles         map[string]string  `json:"html_titles"` // every .html file → its <title>
}

// ChooseEntry resolves the entry to publish. An empty entry uses the automatic
// selection or fails with entry_required carrying the candidates; a given
// entry must name an analysed .html file exactly after CleanAssetPath.
func (p *Prepared) ChooseEntry(entry string) (string, string, error) {
	if entry == "" {
		if p.SelectedEntry != "" {
			return p.SelectedEntry, p.Title, nil
		}
		e := domain.E(domain.CodeEntryRequired, "請選擇入口 HTML 後重新發佈。")
		e.Candidates = p.Candidates
		return "", "", e
	}
	clean, err := CleanAssetPath(entry)
	if err == nil {
		if title, ok := p.HTMLTitles[clean]; ok {
			return clean, title, nil
		}
	}
	e := domain.E(domain.CodeInvalidEntry, "入口必須是上傳內容中的 .html 檔。")
	e.Candidates = p.Candidates
	return "", "", e
}

func tooLargeRaw() error {
	return domain.E(domain.CodeUploadTooLarge, "上傳檔案超過大小上限。")
}

func tooLargeExpanded(what string) error {
	return domain.E(domain.CodeExpandedLimitExceeded, "內容超過上限："+what+"。")
}

func isHTML(name string) bool { return strings.EqualFold(path.Ext(name), ".html") }

// PrepareSingle analyses one uploaded file of the given size: a .html file
// (stored as index.html) or a zip archive. Content-Type is not trusted. dst
// must not exist; on error it is removed.
func PrepareSingle(dst, name string, f io.ReaderAt, size int64, lim Limits) (p *Prepared, err error) {
	if size > lim.RawBytes {
		return nil, tooLargeRaw()
	}
	b, err := newBuilder(dst, lim)
	if err != nil {
		return nil, err
	}
	defer func() { err = b.finish(err) }()

	if isHTML(name) {
		if err := b.addFile("index.html", io.NewSectionReader(f, 0, size)); err != nil {
			return nil, err
		}
		return b.analyse("")
	}
	switch err := checkEOCD(f, size, uint64(lim.Files+lim.DirEntries), uint64(lim.CentralDir)); {
	case errors.Is(err, errNotZip):
		return nil, domain.E(domain.CodeInvalidRequest, "只接受 .html 檔或 zip 壓縮檔。")
	case err != nil:
		return nil, err
	}
	zr, err := zip.NewReader(f, size)
	if err != nil {
		return nil, unsafeArchive("壓縮檔格式錯誤。")
	}
	return b.extractZip(zr)
}

// PrepareFiles analyses a multi-file upload: next yields (relative path, body)
// until io.EOF. Paths are site-root relative, so no top folder is stripped.
func PrepareFiles(dst string, next func() (string, io.Reader, error), lim Limits) (p *Prepared, err error) {
	b, err := newBuilder(dst, lim)
	if err != nil {
		return nil, err
	}
	defer func() { err = b.finish(err) }()
	var raw int64
	for {
		name, r, err := next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		clean, err := CleanAssetPath(name)
		if err != nil {
			return nil, unsafeArchive("檔案路徑不安全：" + name)
		}
		cr := &countReader{r: r, left: lim.RawBytes - raw}
		switch classify(clean) {
		case pathIgnored:
			b.ignored++
			if _, err := io.Copy(io.Discard, cr); err != nil {
				if cr.over {
					return nil, tooLargeRaw()
				}
				return nil, err
			}
			raw += cr.n
			continue
		case pathHidden:
			return nil, unsafeArchive("不接受隱藏檔：" + clean)
		}
		if err := b.addFile(clean, cr); err != nil {
			if cr.over {
				return nil, tooLargeRaw()
			}
			return nil, err
		}
		raw += cr.n
	}
	return b.analyse("")
}

// countReader fails once more than left bytes are read.
type countReader struct {
	r    io.Reader
	n    int64
	left int64
	over bool
}

var errRawLimit = errors.New("raw limit")

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > c.left {
		c.over = true
		return n, errRawLimit
	}
	return n, err
}

type zipItem struct {
	f    *zip.File
	name string
	dir  bool
}

func (b *builder) extractZip(zr *zip.Reader) (*Prepared, error) {
	var items []zipItem
	for _, f := range zr.File {
		name, big5, err := decodeName(f)
		if err != nil {
			return nil, err
		}
		mode := f.Mode()
		dir := mode.IsDir() || strings.HasSuffix(f.Name, "/")
		if mode&os.ModeSymlink != 0 || (!dir && !mode.IsRegular()) {
			return nil, unsafeArchive("壓縮檔含連結或特殊檔案：" + name)
		}
		if f.Flags&0x1 != 0 {
			return nil, unsafeArchive("不接受加密的壓縮檔。")
		}
		clean, err := CleanAssetPath(name)
		if err != nil {
			return nil, unsafeArchive("壓縮檔含不安全的路徑：" + name)
		}
		switch classify(clean) {
		case pathIgnored:
			if !dir {
				b.ignored++
			}
			continue
		case pathHidden:
			return nil, unsafeArchive("不接受隱藏檔：" + clean)
		}
		if big5 {
			b.big5++
		}
		items = append(items, zipItem{f: f, name: clean, dir: dir})
	}

	prefix := commonTop(items)
	for _, it := range items {
		name := it.name
		if prefix != "" {
			if name == prefix {
				continue
			}
			name = strings.TrimPrefix(name, prefix+"/")
		}
		if it.dir {
			if err := b.addDir(name); err != nil {
				return nil, err
			}
			continue
		}
		rc, err := it.f.Open()
		if err != nil {
			return nil, unsafeArchive("壓縮檔內容無法解壓：" + name)
		}
		err = b.addFile(name, rc)
		rc.Close()
		if err != nil {
			return nil, err
		}
	}
	return b.analyse(prefix)
}

// commonTop returns the single top-level folder shared by every item, or "".
func commonTop(items []zipItem) string {
	if len(items) == 0 {
		return ""
	}
	top := strings.SplitN(items[0].name, "/", 2)[0]
	for _, it := range items {
		first, rest, nested := strings.Cut(it.name, "/")
		if first != top || (!nested && !it.dir) || (nested && rest == "") {
			return ""
		}
	}
	return top
}

// decodeName applies §16.2: a UTF-8-flagged name must be valid UTF-8; an
// unflagged name is used as UTF-8 if valid, else strictly decoded as Big5.
func decodeName(f *zip.File) (string, bool, error) {
	raw := f.Name
	if utf8.ValidString(raw) {
		return raw, false, nil
	}
	bad := unsafeArchive("壓縮檔內有無法辨識編碼的檔名。")
	if f.Flags&0x800 != 0 {
		return "", false, bad
	}
	dec, err := traditionalchinese.Big5.NewDecoder().String(raw)
	if err != nil || strings.ContainsRune(dec, utf8.RuneError) {
		return "", false, bad
	}
	return dec, true, nil
}

// builder writes validated entries under a private root, enforcing limits and
// rejecting duplicate, case-folded and file-versus-directory collisions.
type builder struct {
	dst     string
	root    *os.Root
	lim     Limits
	kinds   map[string]bool   // path → isDir
	fold    map[string]string // lower(path) → path
	files   []string
	dirs    []string
	total   int64
	ignored int
	big5    int
}

func newBuilder(dst string, lim Limits) (*builder, error) {
	if err := os.Mkdir(dst, 0o700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dst)
	if err != nil {
		os.RemoveAll(dst)
		return nil, err
	}
	return &builder{dst: dst, root: root, lim: lim, kinds: map[string]bool{}, fold: map[string]string{}}, nil
}

// finish closes the root and removes dst when err is non-nil.
func (b *builder) finish(err error) error {
	b.root.Close()
	if err != nil {
		os.RemoveAll(b.dst)
	}
	return err
}

// foldKey is the collision key: Unicode case folding, then NFC (§16.2).
func foldKey(p string) string { return norm.NFC.String(cases.Fold().String(p)) }

func collision(p string) error { return unsafeArchive("檔名重複或大小寫衝突：" + p) }

func (b *builder) register(p string, dir bool) (isNew bool, err error) {
	key := foldKey(p)
	if prev, ok := b.fold[key]; ok {
		if prev == p && dir && b.kinds[p] {
			return false, nil
		}
		return false, collision(p)
	}
	b.fold[key] = p
	b.kinds[p] = dir
	return true, nil
}

func (b *builder) addDir(p string) error {
	if parent := path.Dir(p); parent != "." {
		if err := b.addDir(parent); err != nil {
			return err
		}
	}
	isNew, err := b.register(p, true)
	if err != nil || !isNew {
		return err
	}
	b.dirs = append(b.dirs, p)
	if len(b.dirs) > b.lim.DirEntries {
		return tooLargeExpanded(fmt.Sprintf("資料夾超過 %d 個", b.lim.DirEntries))
	}
	if err := b.root.Mkdir(p, 0o700); os.IsExist(err) {
		return collision(p)
	} else if err != nil {
		return err
	}
	d, err := b.root.Open(p)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Chmod(0o700)
}

func (b *builder) checkSpace() error {
	free, err := freeBytes(b.dst)
	if err != nil {
		return err
	}
	if free < b.lim.ReserveBytes {
		return domain.E(domain.CodeStorageUnavailable, "伺服器磁碟空間不足，暫時無法上傳。")
	}
	return nil
}

func (b *builder) addFile(p string, r io.Reader) error {
	if parent := path.Dir(p); parent != "." {
		if err := b.addDir(parent); err != nil {
			return err
		}
	}
	if _, err := b.register(p, false); err != nil {
		return err
	}
	b.files = append(b.files, p)
	if len(b.files) > b.lim.Files {
		return tooLargeExpanded(fmt.Sprintf("檔案超過 %d 個", b.lim.Files))
	}
	if err := b.checkSpace(); err != nil {
		return err
	}
	f, err := b.root.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if os.IsExist(err) {
		return collision(p) // the filesystem folds names we did not
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	buf := make([]byte, 32<<10)
	var sinceCheck int64
	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			b.total += int64(n)
			if b.total > b.lim.ExpandedBytes {
				return tooLargeExpanded("解壓後超過大小上限")
			}
			if _, err := f.Write(buf[:n]); err != nil {
				return err
			}
			if sinceCheck += int64(n); sinceCheck > 8<<20 {
				sinceCheck = 0
				if err := b.checkSpace(); err != nil {
					return err
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			if errors.Is(rerr, zip.ErrFormat) || errors.Is(rerr, zip.ErrChecksum) || errors.Is(rerr, zip.ErrAlgorithm) {
				return unsafeArchive("壓縮檔內容損毀或格式不符：" + p)
			}
			return rerr
		}
	}
	return f.Sync()
}

// analyse syncs directories, reads titles and selects the entry (§6.3, §16.3).
func (b *builder) analyse(prefix string) (*Prepared, error) {
	for _, d := range append(b.dirs, ".") {
		if err := b.syncDir(d); err != nil {
			return nil, err
		}
	}
	p := &Prepared{
		SizeBytes: b.total, FileCount: len(b.files), IgnoredCount: b.ignored,
		StrippedPrefix: prefix, Big5ConvertedCount: b.big5, HTMLTitles: map[string]string{},
	}
	var htmls, rootHTML []string
	for _, f := range b.files {
		if !isHTML(f) {
			continue
		}
		title, err := b.title(f)
		if err != nil {
			return nil, err
		}
		p.HTMLTitles[f] = title
		htmls = append(htmls, f)
		if !strings.Contains(f, "/") {
			rootHTML = append(rootHTML, f)
		}
	}
	if len(htmls) == 0 {
		return nil, domain.E(domain.CodeNoHTML, "上傳內容沒有任何 .html 檔。")
	}
	sort.Strings(htmls)
	switch {
	case p.HTMLTitles["index.html"] != "" || hasFile(htmls, "index.html"):
		p.SelectedEntry = "index.html"
	case len(rootHTML) == 1:
		p.SelectedEntry = rootHTML[0]
	default:
		for _, h := range htmls {
			p.Candidates = append(p.Candidates, domain.Candidate{Path: h, Title: p.HTMLTitles[h]})
		}
	}
	if p.SelectedEntry != "" {
		p.Title = p.HTMLTitles[p.SelectedEntry]
	}
	return p, nil
}

func hasFile(sorted []string, name string) bool {
	i := sort.SearchStrings(sorted, name)
	return i < len(sorted) && sorted[i] == name
}

func (b *builder) syncDir(d string) error {
	f, err := b.root.Open(d)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func (b *builder) title(p string) (string, error) {
	f, err := b.root.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return ExtractTitle(io.LimitReader(f, 64<<10)), nil
}

// ExtractTitle returns the first <title> text, whitespace-collapsed and cut to
// 200 runes; "" when there is none.
func ExtractTitle(r io.Reader) string {
	z := html.NewTokenizer(r)
	var sb strings.Builder
	in := false
	for {
		switch z.Next() {
		case html.ErrorToken:
			return cleanTitle(sb.String())
		case html.StartTagToken:
			if name, _ := z.TagName(); string(name) == "title" {
				in = true
			}
		case html.EndTagToken:
			if name, _ := z.TagName(); in && string(name) == "title" {
				return cleanTitle(sb.String())
			}
		case html.TextToken:
			if in {
				sb.Write(z.Text())
			}
		}
	}
}

func cleanTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxTitleRunes {
		s = string(r[:maxTitleRunes])
	}
	return s
}
