//go:build windows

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

const createNoWindow = 0x08000000

const AgentTCPAddr = "localhost:2376"

const (
	DistroName = "wingocker"

	AgentSocketPath = "/run/wingocker-agent.sock"

	AgentBinPath = "/usr/local/bin/wingocker-agent"
)

type Manager struct {
	log             *logrus.Logger
	dataDir         string
	agentBinaryPath string
}

func NewManager(dataDir, agentBinaryPath string, log *logrus.Logger) *Manager {
	return &Manager{
		log:             log,
		dataDir:         dataDir,
		agentBinaryPath: agentBinaryPath,
	}
}

func (m *Manager) EnsureReady(ctx context.Context) error {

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

		m.log.WithError(err).Warn("wsl: could not install networking packages (iproute2/iptables)")
	}

	if err := m.installAgent(ctx); err != nil {
		return fmt.Errorf("wsl: install agent: %w", err)
	}

	return nil
}

func (m *Manager) StartAgent(ctx context.Context) error {
	_, err := m.launchAgent(ctx)
	return err
}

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

		exitErr := cmd.Wait()
		if ctx.Err() != nil {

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

func (m *Manager) launchAgent(ctx context.Context) (*exec.Cmd, error) {
	m.log.Info("wsl: starting wingocker-agent inside WSL2")

	m.run(ctx, "pkill", "-f", "wingocker-agent")

	m.run(ctx, "rm", "-f", AgentSocketPath)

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

func (m *Manager) StopAgent(ctx context.Context) error {
	return m.run(ctx, "pkill", "-TERM", "-f", "wingocker-agent")
}

func WSLLinuxPath(windowsPath string) string {
	if len(windowsPath) >= 3 && windowsPath[1] == ':' {
		drive := strings.ToLower(string(windowsPath[0]))
		rest := filepath.ToSlash(windowsPath[3:])
		return "/mnt/" + drive + "/" + rest
	}
	return filepath.ToSlash(windowsPath)
}

func (m *Manager) checkWSL2Available() error {
	out, err := exec.Command("wsl.exe", "--status").CombinedOutput()
	if err != nil {
		return fmt.Errorf("wsl.exe not found or WSL not installed: %w", err)
	}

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

	clean := strings.ReplaceAll(string(out), "\x00", "")
	for _, line := range strings.Split(clean, "\n") {
		if strings.TrimSpace(line) == DistroName {
			return true, nil
		}
	}
	return false, nil
}

func (m *Manager) importDistro(ctx context.Context) error {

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

	linuxSrc := WSLLinuxPath(m.agentBinaryPath)

	m.log.Infof("wsl: installing agent from %s → %s", linuxSrc, AgentBinPath)
	if err := m.run(ctx, "cp", linuxSrc, AgentBinPath); err != nil {
		return err
	}
	return m.run(ctx, "chmod", "+x", AgentBinPath)
}

func (m *Manager) agentTCPReady() bool {
	conn, err := net.DialTimeout("tcp", AgentTCPAddr, time.Second)
	if err != nil {
		return false
	}
	conn.Close()

	resp, err := http.Get("http://" + AgentTCPAddr + "/agent/info")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

func (m *Manager) run(ctx context.Context, args ...string) error {
	cmd := m.wslCmd(ctx, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("wsl run %v: %w\n%s", args, err, out)
	}
	return nil
}

func (m *Manager) wslCmd(ctx context.Context, args ...string) *exec.Cmd {
	wslArgs := []string{"--distribution", DistroName, "--user", "root", "--"}
	wslArgs = append(wslArgs, args...)
	cmd := exec.CommandContext(ctx, "wsl.exe", wslArgs...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	return cmd
}
