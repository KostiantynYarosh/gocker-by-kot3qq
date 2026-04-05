//go:build linux

// Command wingocker-agent is the Linux daemon that runs inside the WSL2 distro.
// It must be run as root (required for overlayfs, namespaces, and runc).
//
// Usage:
//
//	wingocker-agent --socket /run/wingocker-agent.sock --data-dir /var/lib/wingocker
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/sirupsen/logrus"
	"github.com/wingocker/wingocker/internal/utils"
	"github.com/wingocker/wingocker/pkg/agent"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "wingocker-agent: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	socketPath := flag.String("socket", "/run/wingocker-agent.sock", "Unix socket path")
	tcpAddr   := flag.String("tcp", ":2376", "TCP address to listen on (e.g. :2376). Set empty to disable.")
	dataDir   := flag.String("data-dir", "/var/lib/wingocker", "Data directory")
	logLevel  := flag.String("log-level", "info", "Log level: debug, info, warn, error")
	runcPath  := flag.String("runc", "", "Path to runc binary (auto-detected if empty)")
	flag.Parse()

	log := logrus.New()
	log.SetFormatter(&logrus.TextFormatter{FullTimestamp: true})
	if lvl, err := logrus.ParseLevel(*logLevel); err == nil {
		log.SetLevel(lvl)
	}

	if !utils.IsAdmin() {
		return fmt.Errorf("wingocker-agent must run as root (current uid=%d)", os.Getuid())
	}

	log.Infof("wingocker-agent starting | data=%s socket=%s", *dataDir, *socketPath)

	// Create data directories.
	for _, d := range []string{
		*dataDir,
		*dataDir + "/images",
		*dataDir + "/containers",
		*dataDir + "/volumes",
		*dataDir + "/runc-state",
	} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return fmt.Errorf("mkdir %s: %w", d, err)
		}
	}

	// Image manager.
	images, err := agent.NewImageManager(*dataDir, log)
	if err != nil {
		return fmt.Errorf("image manager: %w", err)
	}

	// Network manager (bridge/veth/IPAM).
	netMgr, err := agent.NewNetManager(*dataDir, log)
	if err != nil {
		return fmt.Errorf("network manager: %w", err)
	}

	// Container runner (runc).
	runner := agent.NewRunner(images, netMgr, *dataDir, *runcPath, log)
	if runner.RuncPath() == "" {
		log.Warn("runc not found in PATH — container start will fail until runc is installed")
	} else {
		log.Infof("runc found at %s", runner.RuncPath())
	}

	// HTTP server.
	srv := agent.NewServer(images, runner, netMgr, log)

	// Signal handling.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	errCh := make(chan error, 1)
	// Unix socket listener (used for local in-distro access).
	go func() {
		if err := srv.ListenAndServe(*socketPath); err != nil {
			errCh <- fmt.Errorf("unix: %w", err)
		}
	}()
	// TCP listener — WSL2 auto-forwards this port to Windows localhost,
	// so the Windows daemon can reach us at http://localhost:2376.
	if *tcpAddr != "" {
		go func() {
			if err := srv.ListenAndServeTCP(*tcpAddr); err != nil {
				errCh <- fmt.Errorf("tcp: %w", err)
			}
		}()
	}

	log.Info("wingocker-agent ready")

	select {
	case sig := <-sigCh:
		log.Infof("received %s, shutting down", sig)
	case err := <-errCh:
		return fmt.Errorf("server: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5e9)
	defer cancel()
	return srv.Shutdown(ctx)
}
