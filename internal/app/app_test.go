package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pagehub/internal/config"
	"pagehub/internal/storage"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

func cfg(t *testing.T) config.Config {
	return config.Config{DataDir: filepath.Join(t.TempDir(), "d"), ViewAddr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0", PublicHost: "127.0.0.1"}
}

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func startRun(t *testing.T, c config.Config) (Addrs, context.CancelFunc, chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan Addrs, 1)
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{Config: c, Logger: discard, Ready: ready}) }()
	select {
	case a := <-ready:
		return a, cancel, done
	case err := <-done:
		cancel()
		t.Fatalf("Run exited early: %v", err)
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("Run never became ready")
	}
	return Addrs{}, cancel, done
}

func TestRunServesBothAndShutsDown(t *testing.T) {
	a, cancel, done := startRun(t, cfg(t))
	for _, u := range []string{"http://" + a.View.String() + "/x", "http://" + a.Admin.String() + "/"} {
		resp, err := http.Get(u)
		if err != nil || resp.StatusCode != 200 {
			t.Fatal(u, err)
		}
		resp.Body.Close()
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(35 * time.Second):
		t.Fatal("shutdown hung")
	}
}

func TestRunFailsWhenAdminPortTaken(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	c := cfg(t)
	c.AdminAddr = busy.Addr().String()
	c.ViewAddr = freeAddr(t)
	if err := Run(context.Background(), Options{Config: c, Logger: discard}); err == nil {
		t.Fatal("want error")
	}
	l, err := net.Listen("tcp", c.ViewAddr)
	if err != nil {
		t.Fatal("view listener leaked:", err)
	}
	l.Close()
	// lock must be released too
	lk, err := storage.AcquireLock(c.DataDir)
	if err != nil {
		t.Fatal("lock leaked:", err)
	}
	lk.Release()
}

func TestRunRefusesSecondInstance(t *testing.T) {
	c := cfg(t)
	_, cancel, done := startRun(t, c)
	defer func() { cancel(); <-done }()
	c2 := c
	c2.ViewAddr, c2.AdminAddr = "127.0.0.1:0", "127.0.0.1:0"
	if err := Run(context.Background(), Options{Config: c2, Logger: discard}); !errors.Is(err, storage.ErrLocked) {
		t.Fatalf("want ErrLocked, got %v", err)
	}
}

func TestRunFailsBeforeListeningWhenDataDirUnwritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses permissions")
	}
	parent := t.TempDir()
	os.Chmod(parent, 0o500)
	defer os.Chmod(parent, 0o700)
	c := cfg(t)
	c.DataDir = filepath.Join(parent, "d")
	ready := make(chan Addrs, 1)
	if err := Run(context.Background(), Options{Config: c, Logger: discard, Ready: ready}); err == nil {
		t.Fatal("want error")
	}
	select {
	case <-ready:
		t.Fatal("must not become ready")
	default:
	}
}

func TestShutdownStopsAdminWhileViewBusy(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	c := cfg(t)
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan Addrs, 1)
	done := make(chan error, 1)
	opt := Options{Config: c, Logger: discard, Ready: ready,
		viewHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(entered)
			<-release
		})}
	go func() { done <- Run(ctx, opt) }()
	a := <-ready
	go http.Get("http://" + a.View.String() + "/slow")
	<-entered
	cancel()
	deadline := time.Now().Add(3 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", a.Admin.String(), 200*time.Millisecond)
		if err != nil {
			break // admin stopped accepting while view is still busy
		}
		conn.Close()
		if time.Now().After(deadline) {
			close(release)
			<-done
			t.Fatal("admin kept accepting connections while view request was in flight")
		}
		time.Sleep(50 * time.Millisecond)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSecondInstanceLeavesLayoutUntouched(t *testing.T) {
	c := cfg(t)
	_, cancel, done := startRun(t, c)
	defer func() { cancel(); <-done }()
	sites := filepath.Join(c.DataDir, storage.SitesDir)
	if err := os.Chmod(sites, 0o755); err != nil {
		t.Fatal(err)
	}
	c2 := c
	c2.ViewAddr, c2.AdminAddr = "127.0.0.1:0", "127.0.0.1:0"
	if err := Run(context.Background(), Options{Config: c2, Logger: discard}); !errors.Is(err, storage.ErrLocked) {
		t.Fatalf("want ErrLocked, got %v", err)
	}
	if fi, _ := os.Stat(sites); fi.Mode().Perm() != 0o755 {
		t.Fatalf("second instance modified layout before taking the lock: %v", fi.Mode().Perm())
	}
}
