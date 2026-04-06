//go:build windows

package setup

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

type Config struct {
	DataDir string

	InstallDir string

	DaemonExePath string

	AgentBinPath string

	SkipService bool

	SkipPath bool
}

func DefaultConfig() Config {
	dataDir := `C:\ProgramData\wingocker`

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

func Run(ctx context.Context, cfg Config) error {
	pr := func(msg string) { fmt.Println(" →", msg) }

	fmt.Println()
	fmt.Println("╔══════════════════════════════════════╗")
	fmt.Println("║       Wingocker Setup                ║")
	fmt.Println("╚══════════════════════════════════════╝")
	fmt.Println()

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

	fmt.Println("[3/6] Setting up WSL2 distro (Alpine Linux)...")
	if err := importAlpineDistro(ctx, cfg.DataDir, pr); err != nil {
		return fmt.Errorf("import distro: %w", err)
	}

	fmt.Println("[4/6] Installing runc (OCI container runtime)...")
	if err := installRunc(ctx, cfg.DataDir, pr); err != nil {
		return fmt.Errorf("install runc: %w", err)
	}

	fmt.Println("[5/6] Installing wingocker-agent into WSL2...")
	if err := installAgent(ctx, cfg.AgentBinPath, pr); err != nil {
		return fmt.Errorf("install agent: %w", err)
	}

	if !cfg.SkipService {
		fmt.Println("[6/6] Registering Windows Service...")
		if err := installService(ctx, cfg.DaemonExePath, cfg.DataDir, pr); err != nil {
			return fmt.Errorf("install service: %w", err)
		}
	} else {
		fmt.Println("[6/6] Skipping service registration (--skip-service).")
	}

	if !cfg.SkipPath {
		if err := addToPath(ctx, cfg.InstallDir, pr); err != nil {
			fmt.Printf("  ⚠  Could not add to PATH: %v\n", err)
			fmt.Printf("     Add manually: %s\n", cfg.InstallDir)
		}
	}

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
