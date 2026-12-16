// Package app wires pagehub together and owns the serve lifecycle.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"pagehub/internal/config"
	"pagehub/internal/httpadmin"
	"pagehub/internal/httpview"
	"pagehub/internal/storage"
	"pagehub/internal/store"
)

// Addrs are the actual bound addresses, sent on Options.Ready.
type Addrs struct{ View, Admin net.Addr }

// Options configures Run.
type Options struct {
	Config config.Config
	Logger *slog.Logger
	Ready  chan<- Addrs // optional; receives bound addresses once serving
	// Detector overrides IP auto-detection (tests); zero value = default.
	Detector *config.Detector
}

const shutdownTimeout = 30 * time.Second

// Run starts pagehub and blocks until ctx is cancelled or a server fails.
// Order (design §12.1, §19): lock → layout → DB + migrate → (M1b: recovery)
// → bind both listeners (all-or-nothing) → serve → graceful shutdown.
func Run(ctx context.Context, opt Options) (err error) {
	c, log := opt.Config, opt.Logger
	if log == nil {
		log = slog.Default()
	}
	// The lock file lives in the data dir, so the root must exist first.
	if err := storage.InitLayout(c.DataDir); err != nil {
		return err
	}
	lock, err := storage.AcquireLock(c.DataDir)
	if err != nil {
		return err
	}
	defer lock.Release()

	db, err := store.Open(filepath.Join(c.DataDir, "pagehub.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		return err
	}

	viewLn, err := net.Listen("tcp", c.ViewAddr)
	if err != nil {
		return fmt.Errorf("listen view %s: %w", c.ViewAddr, err)
	}
	adminLn, err := net.Listen("tcp", c.AdminAddr)
	if err != nil {
		viewLn.Close()
		return fmt.Errorf("listen admin %s: %w", c.AdminAddr, err)
	}

	det := config.DefaultDetector()
	if opt.Detector != nil {
		det = *opt.Detector
	}
	hosts := &config.HostResolver{Override: c.PublicHost, Detector: det}
	logURLs(log, c, det, hosts, viewLn.Addr(), adminLn.Addr())

	newServer := func(h http.Handler) *http.Server {
		return &http.Server{
			Handler:           h,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    64 << 10,
			ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		}
	}
	viewSrv, adminSrv := newServer(httpview.New()), newServer(httpadmin.New())

	errc := make(chan error, 2)
	go func() { errc <- serve(viewSrv, viewLn, "view") }()
	go func() { errc <- serve(adminSrv, adminLn, "admin") }()
	if opt.Ready != nil {
		opt.Ready <- Addrs{View: viewLn.Addr(), Admin: adminLn.Addr()}
	}

	var runErr error
	select {
	case <-ctx.Done():
		log.Info("shutting down")
	case runErr = <-errc:
		log.Error("server stopped unexpectedly", "err", runErr)
	}
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if e := viewSrv.Shutdown(sctx); e != nil && runErr == nil {
		runErr = e
	}
	if e := adminSrv.Shutdown(sctx); e != nil && runErr == nil {
		runErr = e
	}
	return runErr
}

func serve(s *http.Server, ln net.Listener, name string) error {
	if err := s.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("%s server: %w", name, err)
	}
	return nil
}

func logURLs(log *slog.Logger, c config.Config, det config.Detector, hosts *config.HostResolver, view, admin net.Addr) {
	if c.PublicHost == "" {
		_, cands, err := det.Detect()
		switch {
		case errors.Is(err, config.ErrLoopbackOnly):
			log.Warn("no intranet IPv4 found; URLs use 127.0.0.1 and are not shareable — set --public-host")
		case len(cands) > 1:
			log.Warn("multiple intranet IPv4 addresses; using the first — set --public-host if wrong", "candidates", fmt.Sprint(cands))
		}
	}
	h := hosts.Host()
	log.Info("pagehub serving",
		"view_url", "http://"+net.JoinHostPort(h, port(view))+"/",
		"admin_url", "http://"+net.JoinHostPort(h, port(admin))+"/",
		"data_dir", c.DataDir)
}

func port(a net.Addr) string {
	if t, ok := a.(*net.TCPAddr); ok {
		return strconv.Itoa(t.Port)
	}
	return ""
}
