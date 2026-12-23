package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"hs2-pilot/internal/assets"
	"hs2-pilot/internal/bridge"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/server"
)

type Options struct {
	API          server.APIReader
	Dev          server.DevController
	Notify       server.NotifyService
	EventHandler http.Handler
	ClickHandler http.Handler
	Logger       *slog.Logger
	SetupApp     func(app *server.App, b *bridge.Bridge)
}

type FileLock struct {
	f *os.File
}

func AcquireLock(dir string) (*FileLock, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	lockDir := filepath.Join(home, "Library", "Caches", "hs2-pilot")
	if err := config.EnsurePrivateDir(lockDir); err != nil {
		return nil, err
	}
	p := filepath.Join(lockDir, "service.lock")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		data, _ := os.ReadFile(p)
		_ = f.Close()
		pid := string(data)
		return nil, protocolAlreadyRunning(pid)
	}
	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_, _ = f.WriteString(strconv.Itoa(os.Getpid()))
	_ = f.Sync()
	return &FileLock{f: f}, nil
}

func protocolAlreadyRunning(pid string) error {
	return fmt.Errorf("another hs2-pilot daemon holds the lock (pid info: %s)", pid)
}

func (l *FileLock) Release() {
	if l != nil && l.f != nil {
		_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
		_ = l.f.Close()
	}
}

func BuildBridge(cfg config.Config) (*bridge.Bridge, error) {
	manifest, err := assets.ManifestInfo()
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(assets.PilotJS()))
	if hex.EncodeToString(sum[:]) != manifest.BundleID {
		return nil, errors.New("embedded pilot.js sha256 does not match embedded manifest bundleId")
	}
	return bridge.New(cfg.HS2Path, assets.PilotJS(), manifest.BundleID), nil
}

func Run(ctx context.Context, dir string, cfg config.Config, opts Options) error {
	if err := cfg.ValidateListenAddr(); err != nil {
		return fmt.Errorf("invalid listenAddr: %w", err)
	}
	if err := config.EnsurePrivateDir(dir); err != nil {
		return err
	}
	lock, err := AcquireLock(dir)
	if err != nil {
		return err
	}
	defer lock.Release()

	b, err := BuildBridge(cfg)
	if err != nil {
		return err
	}
	app := server.NewApp(dir, cfg, b)
	app.API = opts.API
	app.Dev = opts.Dev
	app.Notify = opts.Notify
	app.EventHandler = opts.EventHandler
	app.ClickHandler = opts.ClickHandler
	if opts.SetupApp != nil {
		opts.SetupApp(app, b)
	}
	defer app.Close()

	ln, err := net.Listen("tcp4", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("cannot listen on %s (port conflict or permission): %w", cfg.ListenAddr, err)
	}
	srv := app.HTTPServer()
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}
	logger.Info("hs2-pilot started", "listen", cfg.ListenAddr, "pid", os.Getpid(), "bundleId", b.BundleID)

	select {
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		return nil
	case serr := <-errCh:
		if errors.Is(serr, http.ErrServerClosed) {
			return nil
		}
		return serr
	}
}
