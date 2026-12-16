// Package app wires pagehub together and owns the serve lifecycle.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"pagehub/internal/config"
	"pagehub/internal/httpadmin"
	"pagehub/internal/httpview"
	"pagehub/internal/service"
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
	Version  string

	// test hooks: replace the real handlers
	viewHandler, adminHandler http.Handler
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
	// The lock file lives in the data dir, so only the root is created before
	// locking; everything else happens while holding the lock (§14.2).
	if err := os.MkdirAll(c.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	lock, err := storage.AcquireLock(c.DataDir)
	if err != nil {
		return err
	}
	defer lock.Release()
	if err := storage.InitLayout(c.DataDir); err != nil {
		return err
	}

	db, err := store.Open(filepath.Join(c.DataDir, "pagehub.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		return err
	}

	// The service exists before the listeners so that startup recovery
	// (§15.3) completes before anything can read or write content.
	var contentMu sync.RWMutex
	var viewPort string // set once the view listener is bound
	runCtx, fatal := context.WithCancelCause(ctx)
	defer fatal(nil)
	hosts := &config.HostResolver{Override: c.PublicHost, Detector: detector(opt)}
	svc := service.New(service.Config{
		DB: db, DataDir: c.DataDir, Mu: &contentMu, Logger: log,
		ViewURL: func(p string) string { return "http://" + net.JoinHostPort(hosts.Host(), viewPort) + "/" + p + "/" },
		OnFatal: func(err error) { fatal(fmt.Errorf("content store inconsistent, restart to recover: %w", err)) },
	})
	if err := svc.Recover(ctx); err != nil {
		return fmt.Errorf("startup recovery: %w", err)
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

	viewPort = port(viewLn.Addr())
	logURLs(log, c, hosts.Detector, hosts, viewLn.Addr(), adminLn.Addr())

	newServer := func(h http.Handler) *http.Server {
		return &http.Server{
			Handler:           h,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    64 << 10,
			ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		}
	}
	adminPort := port(adminLn.Addr())
	vh := http.Handler(httpview.New(httpview.Deps{
		DB: db, SitesDir: filepath.Join(c.DataDir, storage.SitesDir), Mu: &contentMu, Logger: log, Unavailable: svc.Broken,
		AdminURL: func() string { return "http://" + net.JoinHostPort(hosts.Host(), adminPort) + "/" },
	}))
	adminURL := func() string { return "http://" + net.JoinHostPort(hosts.Host(), adminPort) + "/" }
	ah := http.Handler(httpadmin.New(httpadmin.Deps{
		Svc: svc, Logger: log, Version: opt.Version, AllowedHost: allowedHost(c.PublicHost),
		AdminURL: adminURL,
		ViewURL:  func() string { return "http://" + net.JoinHostPort(hosts.Host(), viewPort) + "/" },
	}))
	if opt.viewHandler != nil {
		vh = opt.viewHandler
	}
	if opt.adminHandler != nil {
		ah = opt.adminHandler
	}
	viewSrv, adminSrv := newServer(vh), newServer(ah)

	errc := make(chan error, 2)
	go func() { errc <- serve(viewSrv, viewLn, "view") }()
	go func() { errc <- serve(adminSrv, adminLn, "admin") }()
	if opt.Ready != nil {
		opt.Ready <- Addrs{View: viewLn.Addr(), Admin: adminLn.Addr()}
	}

	go sweepLoop(runCtx, svc, log)

	var runErr error
	select {
	case <-runCtx.Done():
		if cause := context.Cause(runCtx); ctx.Err() == nil && cause != nil {
			runErr = cause
			log.Error("stopping", "err", cause)
		} else {
			log.Info("shutting down")
		}
	case runErr = <-errc:
		log.Error("server stopped unexpectedly", "err", runErr)
	}
	// Shut both down concurrently: both stop accepting immediately and share
	// one deadline for in-flight requests.
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	var wg sync.WaitGroup
	shutErrs := make([]error, 2)
	for i, s := range []*http.Server{viewSrv, adminSrv} {
		wg.Add(1)
		go func() { defer wg.Done(); shutErrs[i] = s.Shutdown(sctx) }()
	}
	wg.Wait()
	if runErr == nil {
		runErr = errors.Join(shutErrs...)
	}
	return runErr
}

func detector(opt Options) config.Detector {
	if opt.Detector != nil {
		return *opt.Detector
	}
	return config.DefaultDetector()
}

// sweepLoop clears expired uploads and orphaned directories every 10 minutes.
func sweepLoop(ctx context.Context, svc *service.Service, log *slog.Logger) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := svc.Sweep(ctx); err != nil && ctx.Err() == nil {
				log.Warn("sweep failed", "err", err)
			}
		}
	}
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
