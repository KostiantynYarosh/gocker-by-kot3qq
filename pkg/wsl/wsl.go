//go:build windows

// Package wsl manages the WSL2 distribution that hosts the wingocker Linux agent.
//
// What this package does:
//  1. Checks whether WSL2 is installed and running.
//  2. Ensures the "wingocker" WSL2 distro exists; if not, imports a minimal
//     rootfs tarball (Alpine or Ubuntu-minimal) to create it.
//  3. Ensures the wingocker-agent binary is present inside the distro.
//  4. Starts / stops the agent process inside the distro.
//  5. Returns the Unix socket path that the agent listens on, accessible
//     from Windows via \\wsl$\<distro>\run\wingocker-agent.sock.
package wsl

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sirupsen/logrus"
)

// createNoWindow is the Windows CREATE_NO_WINDOW process creation flag.
// It prevents a console window from appearing when spawning wsl.exe from a
// windowsgui process (wingockerd.exe has no console of its own).
const createNoWindow = 0x08000000

// AgentTCPAddr is the TCP address the agent listens on inside WSL2.
// WSL2 auto-forwards this to Windows localhost.
const AgentTCPAddr = "localhost:2376"

const (
	// DistroName is the WSL2 distribution we create and manage.
	DistroName = "wingocker"

	// AgentSocketPath is the Unix socket path *inside* WSL2.
	AgentSocketPath = "/run/wingocker-agent.sock"

	// AgentBinPath is where we install the agent binary inside WSL2.
	AgentBinPath = "/usr/local/bin/wingocker-agent"
)

// Manager manages the WSL2 distro lifecycle.
type Manager struct {
	log            *logrus.Logger
	dataDir        string // Windows path, e.g. C:\ProgramData\wingocker
	agentBinaryPath string // Windows path to wingocker-agent Linux binary
}

// NewManager creates a WSL Manager.
// agentBinaryPath is the Windows path to the pre-compiled Linux agent binary
// (e.g. bin\wingocker-agent-linux-amd64).
func NewManager(dataDir, agentBinaryPath string, log *logrus.Logger) *Manager {
	return &Manager{
		log:             log,
		dataDir:         dataDir,
		agentBinaryPath: agentBinaryPath,
	}
}

// EnsureReady ensures WSL2 is available, the distro exists, and the agent
// binary is installed. Returns an error if any step fails.
// It retries the WSL2 availability check for up to 60 seconds to handle the
// case where the service starts before the WSL2 VM platform device is ready.
func (m *Manager) EnsureReady(ctx context.Context) error {
	// Retry WSL2 check — at boot the VM platform device may not be ready yet.
	var wslErr error
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if wslErr = m.checkWSL2Available(); wslErr == nil {
			break
		}
		m.log.WithError(wslErr).Warn("wsl: not ready yet, retrying in 5s...")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	if wslErr != nil {
		return fmt.Errorf("wsl: %w", wslErr)
	}

	exists, err := m.distroExists()
	if err != nil {
		return fmt.Errorf("wsl: check distro: %w", err)
	}
	if !exists {
		if err := m.importDistro(ctx); err != nil {
			return fmt.Errorf("wsl: import distro: %w", err)
		}
	}

	if err := m.ensurePackages(ctx); err != nil {
		// Non-fatal: warn but continue — the user may be using a non-Alpine distro.
		m.log.WithError(err).Warn("wsl: could not install networking packages (iproute2/iptables)")
	}

	if err := m.installAgent(ctx); err != nil {
		return fmt.Errorf("wsl: install agent: %w", err)
	}

	return nil
}

// StartAgent starts the wingocker-agent inside the WSL2 distro once and
// returns after the TCP port is reachable. It does NOT block until exit.
// Prefer RunAgent for production use — it automatically restarts on crash.
func (m *Manager) StartAgent(ctx context.Context) error {
	_, err := m.launchAgent(ctx)
	return err
}

// RunAgent starts the agent and restarts it automatically whenever it exits
// unexpectedly. It blocks until ctx is cancelled.
func (m *Manager) RunAgent(ctx context.Context) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		cmd, err := m.launchAgent(ctx)
		if err != nil {
			m.log.WithError(err).Warn("wsl: failed to launch agent, retrying in 5s")
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Second):
			}
			continue
		}

		// Block until the agent process exits.
		exitErr := cmd.Wait()
		if ctx.Err() != nil {
			// Normal shutdown — context was cancelled.
			return ctx.Err()
		}
		m.log.WithError(exitErr).Warn("wsl: agent exited unexpectedly, restarting in 2s")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// launchAgent kills any stale agent, starts a fresh one, waits for the TCP
// port to be reachable, and returns the running *exec.Cmd.
func (m *Manager) launchAgent(ctx context.Context) (*exec.Cmd, error) {
	m.log.Info("wsl: starting wingocker-agent inside WSL2")

	// Kill any stale instance (ignore errors — ok if nothing running).
	m.run(ctx, "pkill", "-f", "wingocker-agent")
	// Remove any stale socket file.
	m.run(ctx, "rm", "-f", AgentSocketPath)

	// Run the agent as a foreground process inside a persistent wsl.exe session.
	// We do NOT use nohup+& because WSL2 may shut down the Linux VM when the
	// wsl.exe that launched the background process exits.  Keeping wsl.exe alive
	// (blocking on the agent) prevents that.
	cmd := exec.CommandContext(ctx,
		"wsl.exe",
		"--distribution", DistroName,
		"--user", "root",
		"--",
		AgentBinPath,
		"--socket", AgentSocketPath,
		"--data-dir", "/var/lib/wingocker",
		"--log-level", "info",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("wsl: start agent process: %w", err)
	}

	// Wait until the agent's TCP port is reachable (up to 20 seconds).
	m.log.Infof("wsl: waiting for agent TCP on %s...", AgentTCPAddr)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if m.agentTCPReady() {
			m.log.Info("wsl: agent TCP ready")
			return cmd, nil
		}
		select {
		case <-ctx.Done():
			cmd.Process.Kill()
			cmd.Wait()
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}

	cmd.Process.Kill()
	cmd.Wait()
	return nil, fmt.Errorf("wsl: agent did not become reachable on %s within 20s", AgentTCPAddr)
}

// StopAgent sends SIGTERM to the agent process inside WSL2.
func (m *Manager) StopAgent(ctx context.Context) error {
	return m.run(ctx, "pkill", "-TERM", "-f", "wingocker-agent")
}

// WSLLinuxPath converts a Windows absolute path to its WSL2 mount path.
// e.g. C:\Users\foo  →  /mnt/c/Users/foo
func WSLLinuxPath(windowsPath string) string {
	if len(windowsPath) >= 3 && windowsPath[1] == ':' {
		drive := strings.ToLower(string(windowsPath[0]))
		rest := filepath.ToSlash(windowsPath[3:])
		return "/mnt/" + drive + "/" + rest
	}
	return filepath.ToSlash(windowsPath)
}

// ─── Private helpers ──────────────────────────────────────────────────────────

func (m *Manager) checkWSL2Available() error {
	out, err := exec.Command("wsl.exe", "--status").CombinedOutput()
	if err != nil {
		return fmt.Errorf("wsl.exe not found or WSL not installed: %w", err)
	}
	// The output contains "Default Version: 2" when WSL2 is the default.
	if !bytes.Contains(out, []byte("2")) {
		m.log.Warn("wsl: WSL default version may not be 2 — containers require WSL2")
	}
	return nil
}

func (m *Manager) distroExists() (bool, error) {
	out, err := exec.Command("wsl.exe", "--list", "--quiet").CombinedOutput()
	if err != nil {
		return false, err
	}
	// wsl --list output uses UTF-16LE on some Windows versions; strip NUL bytes.
	clean := strings.ReplaceAll(string(out), "\x00", "")
	for _, line := range strings.Split(clean, "\n") {
		if strings.TrimSpace(line) == DistroName {
			return true, nil
		}
	}
	return false, nil
}

func (m *Manager) importDistro(ctx context.Context) error {
	// Look for a bundled rootfs tarball next to the daemon binary.
	// We ship a minimal Alpine Linux rootfs tarball as part of the installer.
	rootfsTar := filepath.Join(m.dataDir, "rootfs", "alpine-rootfs.tar")
	if _, err := os.Stat(rootfsTar); os.IsNotExist(err) {
		return fmt.Errorf(
			"WSL2 distro %q not found and rootfs tarball missing at %s\n"+
				"Download it with: wingocker setup",
			DistroName, rootfsTar,
		)
	}

	installDir := filepath.Join(m.dataDir, "wsl-distro")
	if err := os.MkdirAll(installDir, 0755); err != nil {
		return err
	}

	m.log.Infof("wsl: importing distro %s from %s", DistroName, rootfsTar)
	cmd := exec.CommandContext(ctx,
		"wsl.exe", "--import", DistroName, installDir, rootfsTar, "--version", "2",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("wsl --import: %w\n%s", err, out)
	}
	m.log.Infof("wsl: distro %s imported successfully", DistroName)
	return nil
}

// ensurePackages installs the networking tools required by the agent on Alpine.
// Safe to call repeatedly — apk add is a no-op when packages are already present.
func (m *Manager) ensurePackages(ctx context.Context) error {
	m.log.Info("wsl: ensuring iproute2 and iptables are installed")
	return m.run(ctx, "apk", "add", "--no-cache", "iproute2", "iptables")
}

func (m *Manager) installAgent(ctx context.Context) error {
	if m.agentBinaryPath == "" {
		return fmt.Errorf("agent binary path not set; rebuild with `make agent`")
	}
	if _, err := os.Stat(m.agentBinaryPath); err != nil {
		return fmt.Errorf("agent binary not found at %s: %w", m.agentBinaryPath, err)
	}

	// Convert the Windows path to a WSL2-accessible path.
	linuxSrc := WSLLinuxPath(m.agentBinaryPath)

	m.log.Infof("wsl: installing agent from %s → %s", linuxSrc, AgentBinPath)
	if err := m.run(ctx, "cp", linuxSrc, AgentBinPath); err != nil {
		return err
	}
	return m.run(ctx, "chmod", "+x", AgentBinPath)
}

// agentTCPReady returns true when the agent's HTTP endpoint is reachable on localhost.
func (m *Manager) agentTCPReady() bool {
	conn, err := net.DialTimeout("tcp", AgentTCPAddr, time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	// Do a quick HTTP probe to confirm it's the agent and not some other service.
	resp, err := http.Get("http://" + AgentTCPAddr + "/agent/info")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

// run executes a command inside the WSL2 distro and returns any error.
func (m *Manager) run(ctx context.Context, args ...string) error {
	cmd := m.wslCmd(ctx, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("wsl run %v: %w\n%s", args, err, out)
	}
	return nil
}

// wslCmd builds an exec.Cmd that runs args inside the managed WSL2 distro as root.
// CREATE_NO_WINDOW prevents a console window from appearing when wingockerd.exe
// (a windowsgui process) spawns wsl.exe (a console application).
func (m *Manager) wslCmd(ctx context.Context, args ...string) *exec.Cmd {
	wslArgs := []string{"--distribution", DistroName, "--user", "root", "--"}
	wslArgs = append(wslArgs, args...)
	cmd := exec.CommandContext(ctx, "wsl.exe", wslArgs...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	return cmd
}
