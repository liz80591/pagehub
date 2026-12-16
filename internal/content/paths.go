// Package content validates and prepares uploaded HTML content (design §16).
package content

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"pagehub/internal/domain"
)

const (
	MaxPageDepth  = 4
	MaxAssetDepth = 32
	MaxAssetBytes = 1024
	maxTitleRunes = 200
)

var pageSegment = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ValidatePagePath checks a page/folder namespace path (§6.1): 1–4 segments of
// [a-z0-9][a-z0-9_-]{0,63}. Leading and trailing slashes are trimmed. Since a
// segment cannot start with "_", the reserved "_" top level is excluded too.
func ValidatePagePath(p string) (string, error) {
	p = strings.TrimSuffix(strings.TrimPrefix(p, "/"), "/")
	segs := strings.Split(p, "/")
	if p == "" || len(segs) > MaxPageDepth {
		return "", invalidPath()
	}
	for _, s := range segs {
		if !pageSegment.MatchString(s) {
			return "", invalidPath()
		}
	}
	return p, nil
}

func invalidPath() error {
	return domain.E(domain.CodeInvalidPath, "路徑格式不符：1～4 層，每層以小寫英數開頭，只能用小寫英數、- 與 _，每層最多 64 字。")
}

var errAssetPath = errors.New("unsafe asset path")

// CleanAssetPath is the single normalizer for asset paths inside a page (§16.2,
// §16.3): extraction, entry matching and view lookup all use it, so a file
// referenced in NFD still matches the NFC name on disk. It does no URL
// decoding; callers decoding a URL do so exactly once beforehand. One trailing
// slash (a zip directory entry) is accepted and removed.
func CleanAssetPath(p string) (string, error) {
	p = strings.TrimSuffix(p, "/")
	if p == "" || len(p) > MaxAssetBytes || !utf8.ValidString(p) {
		return "", errAssetPath
	}
	for _, r := range p {
		if r == '\\' || unicode.IsControl(r) {
			return "", errAssetPath
		}
	}
	if p[0] == '/' {
		return "", errAssetPath
	}
	if len(p) >= 2 && p[1] == ':' { // Windows drive (C:, c:x)
		return "", errAssetPath
	}
	segs := strings.Split(p, "/")
	if len(segs) > MaxAssetDepth {
		return "", errAssetPath
	}
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return "", errAssetPath
		}
	}
	return norm.NFC.String(p), nil
}

type pathClass int

const (
	pathNormal  pathClass = iota
	pathIgnored           // OS packaging junk: dropped and counted
	pathHidden            // other hidden paths: rejected to avoid leaking secrets
)

// classify decides how to treat hidden or packaging paths (§16.2 item 4).
func classify(p string) pathClass {
	segs := strings.Split(p, "/")
	if segs[0] == "__MACOSX" {
		return pathIgnored
	}
	last := segs[len(segs)-1]
	if last == ".DS_Store" || last == "Thumbs.db" || last == "desktop.ini" || strings.HasPrefix(last, "._") {
		return pathIgnored
	}
	for _, s := range segs {
		if strings.HasPrefix(s, ".") {
			return pathHidden
		}
	}
	return pathNormal
}
