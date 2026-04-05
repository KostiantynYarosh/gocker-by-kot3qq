//go:build windows

// Command wingockerd is the wingocker daemon for Windows.
// It runs as a normal process launched by Task Scheduler at user logon
// (with elevated privileges). This gives it access to WSL2, which is
// per-user and cannot be used from the SYSTEM/LocalService account.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/wingocker/wingocker/pkg/api"
	"github.com/wingocker/wingocker/pkg/container"
	imgpkg "github.com/wingocker/wingocker/pkg/image"
	"github.com/wingocker/wingocker/pkg/network"
	"github.com/wingocker/wingocker/pkg/runtime/wsl2"
	"github.com/wingocker/wingocker/pkg/storage"
	"github.com/wingocker/wingocker/pkg/volume"
	"github.com/wingocker/wingocker/pkg/wsl"
)

var (
	flagDataDir  = flag.String("data-dir", `C:\ProgramData\wingocker`, "Root data directory")
	flagLogLevel = flag.String("log-level", "info", "Log level")
	flagTCP      = flag.String("tcp", "", "Also listen on TCP (e.g. :2375)")
	flagSkipWSL  = flag.Bool("skip-wsl-setup", false, "Skip WSL2 distro setup")
)

func main() {
	flag.Parse()

	log := logrus.New()
	log.SetFormatter(&logrus.TextFormatter{FullTimestamp: true})
	if lvl, err := logrus.ParseLevel(*flagLogLevel); err == nil {
		log.SetLevel(lvl)
	}

	// Log to file so output is visible even when launched by Task Scheduler
	// (which has no visible console window).
	os.MkdirAll(*flagDataDir, 0755)
	logFile := filepath.Join(*flagDataDir, "wingockerd.log")
	if f, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644); err == nil {
		log.SetOutput(f)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := runDaemon(ctx, log); err != nil {
		log.WithError(err).Fatal("wingockerd: fatal error")
	}
}

func runDaemon(ctx context.Context, log *logrus.Logger) error {
	dataDir := *flagDataDir

	log.Infof("starting wingockerd | data-dir=%s", dataDir)

	// Data directories.
	for _, d := range []string{
		dataDir,
		filepath.Join(dataDir, "containers"),
		filepath.Join(dataDir, "images"),
		filepath.Join(dataDir, "volumes"),
		filepath.Join(dataDir, "bin"),
	} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return fmt.Errorf("mkdir %s: %w", d, err)
		}
	}

	// Database.
	db, err := storage.Open(filepath.Join(dataDir, "wingocker.db"))
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer db.Close()

	// Find the agent binary next to the daemon executable.
	// wingockerd.exe and wingocker-agent live in the same install directory.
	agentBin := ""
	if exePath, err := os.Executable(); err == nil {
		agentBin = filepath.Join(filepath.Dir(exePath), "wingocker-agent")
	}
	wslMgr := wsl.NewManager(dataDir, agentBin, log)
	rt := wsl2.New(log)

	// Managers.
	imageStore, err := imgpkg.NewStore(filepath.Join(dataDir, "images"), db)
	if err != nil {
		return fmt.Errorf("image store: %w", err)
	}
	puller := imgpkg.NewPuller(imageStore, log)

	netMgr, err := network.NewManager(db, log)
	if err != nil {
		return fmt.Errorf("network manager: %w", err)
	}

	volMgr, err := volume.NewManager(dataDir, db, log)
	if err != nil {
		return fmt.Errorf("volume manager: %w", err)
	}

	containerMgr, err := container.NewManager(rt, imageStore, db, dataDir, log)
	if err != nil {
		return fmt.Errorf("container manager: %w", err)
	}

	// HTTP API server — start the named pipe FIRST so the CLI can connect
	// immediately while WSL2 initialises in the background.
	srv := api.NewServer(api.Dependencies{
		Containers: containerMgr,
		Images:     imageStore,
		Puller:     puller,
		Networks:   netMgr,
		Volumes:    volMgr,
		Runtime:    rt,
	}, log)

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil {
			errCh <- err
		}
	}()

	if *flagTCP != "" {
		go func() {
			if err := srv.ListenTCP(*flagTCP); err != nil {
				log.WithError(err).Warn("TCP listener error")
			}
		}()
	}

	log.Info("wingockerd ready (pipe open)")

	// Start WSL2 agent in background — container commands work once it's up.
	// RunAgent blocks and automatically restarts the agent if it crashes.
	if !*flagSkipWSL {
		go func() {
			log.Info("WSL2: starting agent in background...")
			if err := wslMgr.EnsureReady(ctx); err != nil {
				log.WithError(err).Error("WSL2: EnsureReady failed")
				return
			}
			if err := wslMgr.RunAgent(ctx); err != nil && ctx.Err() == nil {
				log.WithError(err).Error("WSL2: agent runner exited")
			}
			log.Info("WSL2: agent runner stopped")
		}()
	}

	// Block until SIGINT/SIGTERM or server error.
	select {
	case <-ctx.Done():
		log.Info("wingockerd shutting down")
	case err := <-errCh:
		return fmt.Errorf("server: %w", err)
	}

	if !*flagSkipWSL {
		wslMgr.StopAgent(context.Background())
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutCtx)
}
