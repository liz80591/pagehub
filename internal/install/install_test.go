package install

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var opts = Options{DataDir: "/srv/page-hub", ViewAddr: ":8765", AdminAddr: ":8766", PublicHost: "10.0.0.8", User: "pagehub"}

func TestSystemdUnit(t *testing.T) {
	u := SystemdUnit(opts)
	for _, want := range []string{
		"User=pagehub\n",
		`ExecStart=/usr/local/bin/pagehub serve --data-dir /srv/page-hub --view-addr :8765 --admin-addr :8766 --public-host 10.0.0.8` + "\n",
		"Restart=on-failure", "ReadWritePaths=/srv/page-hub", "ProtectSystem=strict", "NoNewPrivileges=true",
		"WantedBy=multi-user.target", "After=network-online.target",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("unit missing %q\n%s", want, u)
		}
	}
	if q := systemdQuote(`a"b$c%d\e`); q != `"a\"b$$c%%d\\e"` {
		t.Errorf("quote = %s", q)
	}
}

func TestLaunchdPlistIsValidXML(t *testing.T) {
	o := opts
	o.DataDir = "/usr/local/var/pagehub <&>"
	p := LaunchdPlist(o)
	d := xml.NewDecoder(strings.NewReader(p))
	d.Strict = true
	d.Entity = xml.HTMLEntity
	var texts []string
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("invalid XML: %v\n%s", err, p)
		}
		if cd, ok := tok.(xml.CharData); ok && strings.TrimSpace(string(cd)) != "" {
			texts = append(texts, string(cd))
		}
	}
	joined := strings.Join(texts, "|")
	for _, want := range []string{"local.pagehub", "/usr/local/bin/pagehub|serve|--data-dir|/usr/local/var/pagehub <&>", "pagehub|", MacLogPath} {
		if !strings.Contains(joined, want) {
			t.Errorf("plist missing %q: %s", want, joined)
		}
	}
	if runtime.GOOS == "darwin" {
		if _, err := exec.LookPath("plutil"); err == nil {
			f := filepath.Join(t.TempDir(), "p.plist")
			os.WriteFile(f, []byte(p), 0o644)
			if out, err := exec.Command("plutil", "-lint", f).CombinedOutput(); err != nil {
				t.Fatalf("plutil: %v %s", err, out)
			}
		}
	}
}

type fake struct {
	cmds   []string
	chowns map[string]bool
}

func newInstaller(t *testing.T, goos string, euid int) (*Installer, *fake, *bytes.Buffer) {
	f := &fake{chowns: map[string]bool{}}
	out := &bytes.Buffer{}
	self := filepath.Join(t.TempDir(), "pagehub-build")
	os.WriteFile(self, []byte("BINARY"), 0o755)
	return &Installer{
		GOOS: goos, Root: t.TempDir(), EUID: euid, Out: out, Self: self,
		Run:   func(n string, a ...string) error { f.cmds = append(f.cmds, n+" "+strings.Join(a, " ")); return nil },
		Chown: func(p string, uid, gid int) error { f.chowns[p] = true; return nil },
		Lookup: func(n string) (int, int, error) {
			if n == "pagehub" || n == "boss" {
				return 501, 20, nil
			}
			return 0, 0, errors.New("unknown user")
		},
	}, f, out
}

func TestInstallLinux(t *testing.T) {
	in, f, out := newInstaller(t, "linux", 0)
	if err := in.Install(opts); err != nil {
		t.Fatal(err)
	}
	unit, err := os.ReadFile(in.path(UnitPath))
	if err != nil || !strings.Contains(string(unit), "User=pagehub") {
		t.Fatalf("unit: %v", err)
	}
	if b, _ := os.ReadFile(in.path(BinaryPath)); string(b) != "BINARY" {
		t.Fatal("binary not installed")
	}
	if st, err := os.Stat(in.path(opts.DataDir)); err != nil || st.Mode().Perm() != 0o700 || !f.chowns[in.path(opts.DataDir)] {
		t.Fatalf("data dir: %v %v", st, err)
	}
	if strings.Join(f.cmds, ";") != "systemctl stop pagehub.service;systemctl daemon-reload;systemctl enable pagehub.service;systemctl restart pagehub.service" {
		t.Fatalf("cmds = %v", f.cmds)
	}
	if !strings.Contains(out.String(), "sudo -u pagehub /usr/local/bin/pagehub admin create") {
		t.Fatalf("no next step: %s", out)
	}
}

func TestInstallDarwin(t *testing.T) {
	in, f, out := newInstaller(t, "darwin", 0)
	o := opts
	o.User = "boss"
	if err := in.Install(o); err != nil {
		t.Fatal(err)
	}
	if p, err := os.ReadFile(in.path(PlistPath)); err != nil || !strings.Contains(string(p), "<string>boss</string>") {
		t.Fatalf("plist: %v", err)
	}
	if !f.chowns[in.path(MacLogPath)] {
		t.Fatal("log not owned by service user")
	}
	if f.cmds[len(f.cmds)-1] != "launchctl bootstrap system "+PlistPath {
		t.Fatalf("cmds = %v", f.cmds)
	}
	if !strings.Contains(out.String(), "睡眠") || !strings.Contains(out.String(), "防火牆") {
		t.Fatal("macOS warnings missing")
	}
}

func TestInstallRefusals(t *testing.T) {
	in, f, _ := newInstaller(t, "linux", 501)
	if err := in.Install(opts); err == nil || !strings.Contains(err.Error(), "sudo") {
		t.Fatalf("non-root: %v", err)
	}
	in, _, _ = newInstaller(t, "linux", 0)
	o := opts
	o.User = "ghost"
	if err := in.Install(o); err == nil || !strings.Contains(err.Error(), "useradd") {
		t.Fatalf("missing user: %v", err)
	}
	o.User = "root"
	if err := in.Install(o); err == nil {
		t.Fatal("root accepted")
	}
	in, _, _ = newInstaller(t, "windows", 0)
	if err := in.Install(opts); err == nil {
		t.Fatal("windows accepted")
	}
	_ = f
}

func TestDryRunTouchesNothing(t *testing.T) {
	in, f, out := newInstaller(t, "linux", 501)
	in.DryRun = true
	if err := in.Install(opts); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(in.Root)
	if len(ents) != 0 || len(f.cmds) != 0 || len(f.chowns) != 0 {
		t.Fatalf("dry run changed things: %v %v", ents, f.cmds)
	}
	if !strings.Contains(out.String(), "systemctl restart pagehub.service") || !strings.Contains(out.String(), UnitPath) {
		t.Fatalf("dry run output: %s", out)
	}
}

func TestUninstallKeepsData(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		in, f, _ := newInstaller(t, goos, 0)
		o := opts
		o.User = "boss"
		if err := in.Install(o); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(in.path(o.DataDir), "pagehub.db"), []byte("db"), 0o600)
		f.cmds = nil
		if err := in.Uninstall(); err != nil {
			t.Fatal(err)
		}
		def := UnitPath
		if goos == "darwin" {
			def = PlistPath
		}
		if _, err := os.Stat(in.path(def)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: definition kept", goos)
		}
		if _, err := os.Stat(filepath.Join(in.path(o.DataDir), "pagehub.db")); err != nil {
			t.Fatalf("%s: data removed", goos)
		}
		if _, err := os.Stat(in.path(BinaryPath)); err != nil {
			t.Fatalf("%s: binary removed", goos)
		}
		if goos == "linux" && strings.Join(f.cmds, ";") != "systemctl disable --now pagehub.service;systemctl daemon-reload" {
			t.Fatalf("cmds = %v", f.cmds)
		}
		if goos == "darwin" && strings.Join(f.cmds, ";") != "launchctl bootout system/local.pagehub" {
			t.Fatalf("cmds = %v", f.cmds)
		}
	}
}

func TestInstallRefusesUnsafeDataDirs(t *testing.T) {
	for _, d := range []string{"/srv/ph$prod", "/srv/my data", "/home/pagehub/data"} {
		in, _, _ := newInstaller(t, "linux", 0)
		if err := in.Install(Options{DataDir: d, User: "pagehub"}); err == nil {
			t.Errorf("%q accepted", d)
		}
	}
}
