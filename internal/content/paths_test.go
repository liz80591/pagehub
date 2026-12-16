package content

import (
	"strings"
	"testing"
)

func TestValidatePagePath(t *testing.T) {
	ok := []string{"a", "q4-report", "em/q4", "a/b/c/d", "a_b/c-d", "0", strings.Repeat("a", 64)}
	for _, p := range ok {
		if got, err := ValidatePagePath(p); err != nil || got != p {
			t.Errorf("ValidatePagePath(%q) = %q, %v; want ok", p, got, err)
		}
	}
	// Leading/trailing slashes are tolerated and trimmed.
	if got, err := ValidatePagePath("/em/q4/"); err != nil || got != "em/q4" {
		t.Errorf("trim: got %q, %v", got, err)
	}
	bad := []string{"", "/", "A", "a/b/c/d/e", "_static", "-a", "a//b", "a/../b", "中文", "a b",
		strings.Repeat("a", 65), "a/_x", "a.b", "a\\b", "a/./b"}
	for _, p := range bad {
		if _, err := ValidatePagePath(p); err == nil {
			t.Errorf("ValidatePagePath(%q) accepted; want error", p)
		}
	}
}

func TestCleanAssetPath(t *testing.T) {
	nfd := "e\u0301.html" // é decomposed
	cases := map[string]string{
		"index.html":                   "index.html",
		"detail/sales.html":            "detail/sales.html",
		"報告/圖表.png":                    "報告/圖表.png",
		nfd:                            "\u00e9.html",
		"a b/c (1).css":                "a b/c (1).css",
		"dir/":                         "dir", // directory entry form
		strings.Repeat("a/", 31) + "x": strings.Repeat("a/", 31) + "x",
	}
	for in, want := range cases {
		got, err := CleanAssetPath(in)
		if err != nil || got != want {
			t.Errorf("CleanAssetPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{"", "/etc/passwd", "../x", "a/../../x", "a/./b", "a//b", "a\\b", "C:/x", "c:x",
		"//server/share", "a\x00b", "a\x01b", "a\x7fb", "\xff\xfe.html",
		strings.Repeat("a/", 32) + "x", strings.Repeat("x", 1025), "."}
	for _, in := range bad {
		if _, err := CleanAssetPath(in); err == nil {
			t.Errorf("CleanAssetPath(%q) accepted; want error", in)
		}
	}
}

func TestClassifyHidden(t *testing.T) {
	ignore := []string{"__MACOSX/a/._x.html", "__MACOSX", ".DS_Store", "a/.DS_Store", "a/._b.html", "Thumbs.db"}
	for _, p := range ignore {
		if c := classify(p); c != pathIgnored {
			t.Errorf("classify(%q) = %v; want ignored", p, c)
		}
	}
	reject := []string{".git/config", ".env", "a/.env", "a/.secret/b.html", ".htaccess"}
	for _, p := range reject {
		if c := classify(p); c != pathHidden {
			t.Errorf("classify(%q) = %v; want hidden", p, c)
		}
	}
	for _, p := range []string{"index.html", "a/b.css", "a.b/c"} {
		if c := classify(p); c != pathNormal {
			t.Errorf("classify(%q) = %v; want normal", p, c)
		}
	}
}
