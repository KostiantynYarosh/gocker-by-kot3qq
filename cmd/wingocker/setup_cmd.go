//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/wingocker/wingocker/pkg/setup"
)

func newSetupCmd() *cobra.Command {
	var (
		dataDir     string
		installDir  string
		agentBin    string
		skipService bool
		skipPath    bool
	)

	cmd := &cobra.Command{
		Use:   "setup",
		Short: "One-time setup: enable WSL2, install runc, register Windows Service",
		Long: `Performs the full wingocker installation (like Docker Desktop's installer):

  1. Enables WSL2 Windows features (may require a reboot)
  2. Downloads a minimal Alpine Linux rootfs (~3 MB) and imports it as a WSL2 distro
  3. Downloads runc (~10 MB) and installs it inside the distro
  4. Installs wingocker-agent inside the distro
  5. Registers wingockerd.exe as a Windows Service (auto-starts at boot)
  6. Adds the install directory to the system PATH

Must be run as Administrator.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := setup.DefaultConfig()
			if dataDir != "" {
				cfg.DataDir = dataDir
			}
			if installDir != "" {
				cfg.InstallDir = installDir
				cfg.DaemonExePath = filepath.Join(installDir, "wingockerd.exe")
				cfg.AgentBinPath = filepath.Join(installDir, "wingocker-agent")
			}
			if agentBin != "" {
				cfg.AgentBinPath = agentBin
			}
			cfg.SkipService = skipService
			cfg.SkipPath = skipPath

			// If no external agent binary was specified, extract the embedded one
			// to a temp file so setup.Run can copy it into the WSL2 distro.
			if agentBin == "" {
				tmp, err := os.CreateTemp("", "wingocker-agent-*")
				if err != nil {
					return fmt.Errorf("extract embedded agent: %w", err)
				}
				if _, err := tmp.Write(agentBinary); err != nil {
					tmp.Close()
					os.Remove(tmp.Name())
					return fmt.Errorf("extract embedded agent: %w", err)
				}
				tmp.Close()
				defer os.Remove(tmp.Name())
				cfg.AgentBinPath = tmp.Name()
			}

			return setup.Run(context.Background(), cfg)
		},
	}

	cmd.Flags().StringVar(&dataDir, "data-dir", "", `Data directory (default: C:\ProgramData\wingocker)`)
	cmd.Flags().StringVar(&installDir, "install-dir", "", `Install directory (default: C:\Program Files\wingocker)`)
	cmd.Flags().StringVar(&agentBin, "agent-bin", "", "Path to the Linux wingocker-agent binary (default: <install-dir>\\wingocker-agent)")
	cmd.Flags().BoolVar(&skipService, "skip-service", false, "Skip Windows Service registration")
	cmd.Flags().BoolVar(&skipPath, "skip-path", false, "Skip adding install directory to PATH")

	return cmd
}

func newUninstallCmd() *cobra.Command {
	var deleteData bool

	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Stop the service, remove the WSL2 distro, and optionally delete all data",
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Print("Are you sure you want to uninstall wingocker? [y/N]: ")
			var answer string
			fmt.Scanln(&answer)
			if answer != "y" && answer != "Y" {
				fmt.Println("Cancelled.")
				return nil
			}

			pr := func(msg string) { fmt.Println(" →", msg) }
			if err := setup.Uninstall(context.Background(), deleteData, pr); err != nil {
				fmt.Fprintf(os.Stderr, "uninstall error: %v\n", err)
				os.Exit(1)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&deleteData, "delete-data", false, `Also delete C:\ProgramData\wingocker (images, containers, volumes)`)
	return cmd
}
