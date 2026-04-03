//go:build windows

// Package setup implements the one-time setup flow for wingocker.
// It does everything Docker Desktop's installer does automatically:
//  1. Enables WSL2 Windows features
//  2. Downloads and imports a minimal Alpine Linux WSL2 distro
//  3. Downloads and installs runc inside the distro
//  4. Installs the wingocker-agent binary inside the distro
//  5. Registers wingockerd.exe as a Windows Service (auto-start)
//  6. Adds the install directory to the system PATH
package setup

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Config holds all paths and settings for the setup process.
type Config struct {
	// DataDir is the root data directory, e.g. C:\ProgramData\wingocker
	DataDir string

	// InstallDir is where the binaries live, e.g. C:\Program Files\wingocker
	InstallDir string

	// DaemonExePath is the full path to wingockerd.exe
	DaemonExePath string

	// AgentBinPath is the full path to the Linux wingocker-agent binary
	AgentBinPath string

	// SkipService skips Windows Service registration (useful in dev)
	SkipService bool

	// SkipPath skips adding to PATH
	SkipPath bool
}

// DefaultConfig returns a Config with sensible defaults.
// The install directory defaults to the directory containing the running executable,
// so binaries sitting next to wingocker.exe are found automatically.
func DefaultConfig() Config {
	dataDir := `C:\ProgramData\wingocker`

	// Use the directory of the currently running executable as the install dir.
	// This means wherever the user put wingocker.exe, we look there for the
	// other binaries (wingockerd.exe, wingocker-agent).
	installDir := `C:\Program Files\wingocker`
	if exe, err := os.Executable(); err == nil {
		installDir = filepath.Dir(exe)
	}

	return Config{
		DataDir:       dataDir,
		InstallDir:    installDir,
		DaemonExePath: filepath.Join(installDir, "wingockerd.exe"),
		AgentBinPath:  filepath.Join(installDir, "wingocker-agent"),
	}
}

// Run executes the full setup sequence, printing each step to stdout.
// It must be run as Administrator.
func Run(ctx context.Context, cfg Config) error {
	pr := func(msg string) { fmt.Println(" →", msg) }

	fmt.Println()
	fmt.Println("╔══════════════════════════════════════╗")
	fmt.Println("║       Wingocker Setup                ║")
	fmt.Println("╚══════════════════════════════════════╝")
	fmt.Println()

	// ── 1: Create directories ─────────────────────────────────────────────
	fmt.Println("[1/6] Creating data directories...")
	for _, d := range []string{
		cfg.DataDir,
		cfg.InstallDir,
		filepath.Join(cfg.DataDir, "rootfs"),
		filepath.Join(cfg.DataDir, "bin"),
		filepath.Join(cfg.DataDir, "containers"),
		filepath.Join(cfg.DataDir, "images"),
		filepath.Join(cfg.DataDir, "volumes"),
	} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return fmt.Errorf("mkdir %s: %w", d, err)
		}
	}
	pr("Done.")

	// ── 2: Enable WSL2 ───────────────────────────────────────────────────
	fmt.Println("[2/6] Enabling WSL2...")
	needsReboot, err := enableWSL2(ctx, pr)
	if err != nil {
		return fmt.Errorf("enable WSL2: %w", err)
	}
	if needsReboot {
		fmt.Println()
		fmt.Println("  ⚠  A REBOOT IS REQUIRED to finish enabling WSL2.")
		fmt.Println("     After rebooting, run  wingocker setup  again.")
		fmt.Println()
		return nil
	}

	// ── 3: Import Alpine distro ───────────────────────────────────────────
	fmt.Println("[3/6] Setting up WSL2 distro (Alpine Linux)...")
	if err := importAlpineDistro(ctx, cfg.DataDir, pr); err != nil {
		return fmt.Errorf("import distro: %w", err)
	}

	// ── 4: Install runc ───────────────────────────────────────────────────
	fmt.Println("[4/6] Installing runc (OCI container runtime)...")
	if err := installRunc(ctx, cfg.DataDir, pr); err != nil {
		return fmt.Errorf("install runc: %w", err)
	}

	// ── 5: Install agent ──────────────────────────────────────────────────
	fmt.Println("[5/6] Installing wingocker-agent into WSL2...")
	if err := installAgent(ctx, cfg.AgentBinPath, pr); err != nil {
		return fmt.Errorf("install agent: %w", err)
	}

	// ── 6: Windows Service ────────────────────────────────────────────────
	if !cfg.SkipService {
		fmt.Println("[6/6] Registering Windows Service...")
		if err := installService(ctx, cfg.DaemonExePath, cfg.DataDir, pr); err != nil {
			return fmt.Errorf("install service: %w", err)
		}
	} else {
		fmt.Println("[6/6] Skipping service registration (--skip-service).")
	}

	// ── PATH ──────────────────────────────────────────────────────────────
	if !cfg.SkipPath {
		if err := addToPath(ctx, cfg.InstallDir, pr); err != nil {
			fmt.Printf("  ⚠  Could not add to PATH: %v\n", err)
			fmt.Printf("     Add manually: %s\n", cfg.InstallDir)
		}
	}

	// ── Done ──────────────────────────────────────────────────────────────
	fmt.Println()
	fmt.Println("╔══════════════════════════════════════════════════════╗")
	fmt.Println("║  Wingocker setup complete!                           ║")
	fmt.Println("║                                                      ║")
	fmt.Println("║  The daemon is running as a Windows Service.         ║")
	fmt.Println("║  Open a NEW terminal and try:                        ║")
	fmt.Println("║                                                      ║")
	fmt.Println("║    wingocker version                                 ║")
	fmt.Println("║    wingocker pull nginx:alpine                       ║")
	fmt.Println("║    wingocker run nginx:alpine echo hello             ║")
	fmt.Println("╚══════════════════════════════════════════════════════╝")
	fmt.Println()
	return nil
}

// Uninstall stops the service, removes the WSL2 distro, and optionally
// deletes all data.
func Uninstall(ctx context.Context, deleteData bool, pr func(string)) error {
	if err := uninstallService(ctx, pr); err != nil {
		return err
	}

	pr("Removing WSL2 distro...")
	out, err := exec.CommandContext(ctx, "wsl.exe", "--unregister", wslDistro).CombinedOutput()
	if err != nil {
		pr(fmt.Sprintf("(distro may not exist: %s)", out))
	}

	if deleteData {
		pr(`Deleting C:\ProgramData\wingocker...`)
		os.RemoveAll(`C:\ProgramData\wingocker`)
	}

	pr("Wingocker uninstalled.")
	return nil
}
