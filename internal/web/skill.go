package web

import (
	"archive/zip"
	"bytes"
	"embed"
	"text/template"
	"time"
)

//go:embed skill/*.tmpl
var skillFS embed.FS

var (
	skillTmpl = template.Must(template.ParseFS(skillFS, "skill/SKILL.md.tmpl"))
	llmsTmpl  = template.Must(template.ParseFS(skillFS, "skill/llms.txt.tmpl"))
)

// SkillInfo fills the skill and llms.txt templates. URLs end with "/".
type SkillInfo struct {
	AdminURL string
	ViewURL  string
	Version  string
	Date     string
}

// BuildDate is the skill's update date, injected at build time:
// -ldflags "-X pagehub/internal/web.BuildDate=2026-12-16". Development
// builds show "開發版" rather than a misleading restart date.
var BuildDate = "開發版"

func render(t *template.Template, info SkillInfo) []byte {
	if info.Date == "" {
		info.Date = BuildDate
	}
	var b bytes.Buffer
	if err := t.Execute(&b, info); err != nil {
		panic(err) // templates are embedded and fixed
	}
	return b.Bytes()
}

// SkillMarkdown is the SKILL.md shown on the AI page and shipped in the zip.
func SkillMarkdown(info SkillInfo) []byte { return render(skillTmpl, info) }

// LLMsText is /llms.txt.
func LLMsText(info SkillInfo) []byte { return render(llmsTmpl, info) }

// SkillZip returns a zip whose only entry is pagehub-publish/SKILL.md (§20).
func SkillZip(info SkillInfo) ([]byte, error) {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	h := &zip.FileHeader{Name: "pagehub-publish/SKILL.md", Method: zip.Deflate, Modified: time.Now()}
	h.SetMode(0o644)
	w, err := zw.CreateHeader(h)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(SkillMarkdown(info)); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
