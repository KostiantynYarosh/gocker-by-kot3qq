//go:build windows

package setup

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	// Alpine minirootfs — a ~3 MB tarball that becomes our WSL2 distro.
	alpineRootfsURL = "https://dl-cdn.alpinelinux.org/alpine/v3.19/releases/x86_64/alpine-minirootfs-3.19.1-x86_64.tar.gz"

	// runc static binary from the official GitHub release.
	runcURL     = "https://github.com/opencontainers/runc/releases/download/v1.1.14/runc.amd64"
	runcVersion = "v1.1.14"

	// WSL2 Linux kernel update package (Microsoft official).
	wsl2KernelURL = "https://wslstorestorage.blob.core.windows.net/wslblob/wsl_update_x64.msi"

	wslDistro = "wingocker"
)

// enableWSL2 enables the WSL and VirtualMachinePlatform Windows features,
// then sets WSL default version to 2.
// Returns true if a reboot is required.
func enableWSL2(ctx context.Context, print func(string)) (needsReboot bool, err error) {
	print("Checking WSL2 status...")

	// Check if wsl.exe exists and WSL2 is already set up.
	if _, err := exec.LookPath("wsl.exe"); err == nil {
		out, _ := exec.CommandContext(ctx, "wsl.exe", "--status").CombinedOutput()
		if bytes.Contains(out, []byte("2")) || bytes.Contains(out, []byte("Default Version: 2")) {
			// Features are on but the kernel package may still be missing.
			// installWSL2Kernel is safe to call even when already up to date.
			print("WSL2 features already enabled, ensuring kernel is installed...")
			if err := installWSL2Kernel(ctx, print); err != nil {
				return false, fmt.Errorf("install WSL2 kernel: %w", err)
			}
			exec.CommandContext(ctx, "wsl.exe", "--set-default-version", "2").Run()
			return false, nil
		}
	}

	print("Enabling WSL Windows feature (this may take a minute)...")
	if err := dismEnableFeature(ctx, "Microsoft-Windows-Subsystem-Linux"); err != nil {
		return false, fmt.Errorf("enable WSL feature: %w", err)
	}

	print("Enabling VirtualMachinePlatform feature...")
	if err := dismEnableFeature(ctx, "VirtualMachinePlatform"); err != nil {
		return false, fmt.Errorf("enable VirtualMachinePlatform: %w", err)
	}

	if err := installWSL2Kernel(ctx, print); err != nil {
		return false, fmt.Errorf("install WSL2 kernel: %w", err)
	}

	// Set WSL default version to 2.
	exec.CommandContext(ctx, "wsl.exe", "--set-default-version", "2").Run()

	print("WSL2 features enabled. A reboot is required to continue.")
	return true, nil
}

// installWSL2Kernel downloads and silently installs the WSL2 Linux kernel MSI
// if it is not already present.
func installWSL2Kernel(ctx context.Context, print func(string)) error {
	// Try wsl --update first (available on Windows 11 / recent Win10).
	if out, err := exec.CommandContext(ctx, "wsl.exe", "--update").CombinedOutput(); err == nil {
		_ = out
		print("WSL2 kernel updated via wsl --update.")
		return nil
	}

	// Fall back: download the MSI and install it silently.
	print("Downloading WSL2 Linux kernel update (~7 MB)...")
	msiPath := os.TempDir() + `\wsl_update_x64.msi`
	if err := Download(wsl2KernelURL, msiPath, func(dl, total int64) {
		if total > 0 {
			fmt.Printf("\r  %s / %s (%d%%)   ", humanBytes(dl), humanBytes(total), dl*100/total)
		}
	}); err != nil {
		return fmt.Errorf("download kernel MSI: %w", err)
	}
	fmt.Println()

	print("Installing WSL2 kernel (silent)...")
	out, err := exec.CommandContext(ctx,
		"msiexec.exe", "/i", msiPath, "/quiet", "/norestart",
	).CombinedOutput()
	if err != nil {
		return fmt.Errorf("msiexec: %w\n%s", err, out)
	}
	os.Remove(msiPath)
	print("WSL2 kernel installed.")
	return nil
}

// importAlpineDistro downloads the Alpine rootfs tarball and imports it as
// the "wingocker" WSL2 distro.
func importAlpineDistro(ctx context.Context, dataDir string, print func(string)) error {
	// Check if already imported.
	if distroExists(ctx) {
		print(fmt.Sprintf("WSL2 distro %q already exists, skipping import.", wslDistro))
		return nil
	}

	rootfsTar := filepath.Join(dataDir, "rootfs", "alpine-rootfs.tar.gz")
	installDir := filepath.Join(dataDir, "wsl-distro")

	print(fmt.Sprintf("Downloading Alpine Linux rootfs (~3 MB) from %s", alpineRootfsURL))
	if err := Download(alpineRootfsURL, rootfsTar, func(dl, total int64) {
		if total > 0 {
			pct := dl * 100 / total
			fmt.Printf("\r  %s / %s (%d%%)   ", humanBytes(dl), humanBytes(total), pct)
		}
	}); err != nil {
		return fmt.Errorf("download alpine rootfs: %w", err)
	}
	fmt.Println() // newline after progress

	if err := os.MkdirAll(installDir, 0755); err != nil {
		return err
	}

	print(fmt.Sprintf("Importing distro %q into %s ...", wslDistro, installDir))
	out, err := exec.CommandContext(ctx,
		"wsl.exe", "--import", wslDistro, installDir, rootfsTar, "--version", "2",
	).CombinedOutput()
	if err != nil {
		return fmt.Errorf("wsl --import: %w\n%s", err, out)
	}

	// Basic Alpine setup: update apk, install essential packages.
	print("Configuring Alpine distro (installing bash, util-linux, ca-certificates)...")
	cmds := [][]string{
		{"apk", "update"},
		{"apk", "add", "--no-cache", "bash", "util-linux", "ca-certificates", "iptables", "kmod"},
		{"mkdir", "-p", "/var/lib/wingocker", "/run"},
		// Load overlay kernel module — WSL2 kernel has it built-in so modprobe
		// may exit non-zero but the module will still be available.
		{"sh", "-c", "modprobe overlay 2>/dev/null || true"},
	}
	for _, cmd := range cmds {
		if out, err := wslRun(ctx, cmd...); err != nil {
			return fmt.Errorf("distro setup %v: %w\n%s", cmd, err, out)
		}
	}

	print(fmt.Sprintf("Distro %q imported and configured.", wslDistro))
	return nil
}

// installRunc downloads the static runc binary and places it inside the distro.
func installRunc(ctx context.Context, dataDir string, print func(string)) error {
	// Check if already installed.
	if out, err := wslRun(ctx, "runc", "--version"); err == nil {
		if bytes.Contains(out, []byte("runc")) {
			print("runc already installed inside distro.")
			return nil
		}
	}

	runcLocal := filepath.Join(dataDir, "bin", "runc")
	print(fmt.Sprintf("Downloading runc %s (~10 MB)...", runcVersion))
	if err := Download(runcURL, runcLocal, func(dl, total int64) {
		if total > 0 {
			fmt.Printf("\r  %s / %s (%d%%)   ", humanBytes(dl), humanBytes(total), dl*100/total)
		}
	}); err != nil {
		return fmt.Errorf("download runc: %w", err)
	}
	fmt.Println()

	// Copy runc into the distro.
	linuxSrc := windowsToWSLPath(runcLocal)
	print("Installing runc into distro...")
	cmds := [][]string{
		{"cp", linuxSrc, "/usr/local/bin/runc"},
		{"chmod", "+x", "/usr/local/bin/runc"},
	}
	for _, cmd := range cmds {
		if out, err := wslRun(ctx, cmd...); err != nil {
			return fmt.Errorf("install runc %v: %w\n%s", cmd, err, out)
		}
	}

	// Verify.
	if out, err := wslRun(ctx, "runc", "--version"); err != nil || !bytes.Contains(out, []byte("runc")) {
		return fmt.Errorf("runc verification failed: %s", out)
	}
	print("runc installed successfully.")
	return nil
}

// installAgent copies the wingocker-agent Linux binary into the distro.
func installAgent(ctx context.Context, agentBinPath string, print func(string)) error {
	if _, err := os.Stat(agentBinPath); err != nil {
		return fmt.Errorf("agent binary not found at %s — run `make agent` first", agentBinPath)
	}

	linuxSrc := windowsToWSLPath(agentBinPath)
	print(fmt.Sprintf("Installing wingocker-agent from %s ...", agentBinPath))

	cmds := [][]string{
		{"cp", linuxSrc, "/usr/local/bin/wingocker-agent"},
		{"chmod", "+x", "/usr/local/bin/wingocker-agent"},
	}
	for _, cmd := range cmds {
		if out, err := wslRun(ctx, cmd...); err != nil {
			return fmt.Errorf("install agent %v: %w\n%s", cmd, err, out)
		}
	}

	print("wingocker-agent installed.")
	return nil
}

// dismEnableFeature runs DISM to enable a Windows feature.
// Exit code 3010 (ERROR_SUCCESS_REBOOT_REQUIRED) is treated as success.
func dismEnableFeature(ctx context.Context, feature string) error {
	cmd := exec.CommandContext(ctx,
		"dism.exe", "/online", "/enable-feature",
		"/featurename:"+feature,
		"/all", "/norestart",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		// 3010 = ERROR_SUCCESS_REBOOT_REQUIRED — feature enabled, reboot needed.
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 3010 {
			return nil
		}
		return fmt.Errorf("%w\n%s", err, out)
	}
	return nil
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

func distroExists(ctx context.Context) bool {
	out, err := exec.CommandContext(ctx, "wsl.exe", "--list", "--quiet").CombinedOutput()
	if err != nil {
		return false
	}
	clean := strings.ReplaceAll(string(out), "\x00", "")
	for _, line := range strings.Split(clean, "\n") {
		if strings.TrimSpace(line) == wslDistro {
			return true
		}
	}
	return false
}

func wslRun(ctx context.Context, args ...string) ([]byte, error) {
	wslArgs := []string{"--distribution", wslDistro, "--user", "root", "--"}
	wslArgs = append(wslArgs, args...)
	return exec.CommandContext(ctx, "wsl.exe", wslArgs...).CombinedOutput()
}

// windowsToWSLPath converts C:\foo\bar → /mnt/c/foo/bar
func windowsToWSLPath(p string) string {
	if len(p) >= 3 && p[1] == ':' {
		drive := strings.ToLower(string(p[0]))
		rest := filepath.ToSlash(p[3:])
		return "/mnt/" + drive + "/" + rest
	}
	return filepath.ToSlash(p)
}
