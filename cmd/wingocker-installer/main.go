//go:build windows

package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/wingocker/wingocker/pkg/setup"
)

var cliExe []byte

var daemonExe []byte

var agentBin []byte

const (
	installDir = `C:\Program Files\wingocker`
	dataDir    = `C:\ProgramData\wingocker`
)

func main() {
	silent := flag.Bool("silent", false, "Run without prompts using all defaults")
	uninstall := flag.Bool("uninstall", false, "Remove wingocker (stop service, delete distro)")
	deleteData := flag.Bool("delete-data", false, "With --uninstall: also delete all images/containers/volumes")
	flag.Parse()

	if err := run(*silent, *uninstall, *deleteData); err != nil {
		fmt.Fprintf(os.Stderr, "\nError: %v\n", err)
		if !*silent {
			fmt.Println("\nPress Enter to close...")
			fmt.Scanln()
		}
		os.Exit(1)
	}

	if !*silent {
		fmt.Println("\nPress Enter to close...")
		fmt.Scanln()
	}
}

func run(silent, doUninstall, deleteData bool) error {
	ctx := context.Background()
	pr := func(msg string) { fmt.Println(" →", msg) }

	if doUninstall {
		return setup.Uninstall(ctx, deleteData, pr)
	}

	chosenInstallDir := installDir
	chosenDataDir := dataDir

	if !silent {
		fmt.Println()
		fmt.Printf("Install directory : %s\n", chosenInstallDir)
		fmt.Printf("Data directory    : %s\n", chosenDataDir)
		fmt.Print("\nProceed with these paths? [Y/n/c] (c = custom): ")
		var answer string
		fmt.Scanln(&answer)

		switch answer {
		case "n", "N":
			fmt.Println("Cancelled.")
			return nil

		case "c", "C":
			fmt.Println()
			fmt.Printf("Install directory [%s]: ", chosenInstallDir)
			var input string
			fmt.Scanln(&input)
			if input != "" {
				chosenInstallDir = input
			}

			fmt.Printf("Data directory    [%s]: ", chosenDataDir)
			fmt.Scanln(&input)
			if input != "" {
				chosenDataDir = input
			}

			fmt.Println()
			fmt.Printf("Install directory : %s\n", chosenInstallDir)
			fmt.Printf("Data directory    : %s\n", chosenDataDir)
			fmt.Print("\nProceed? [Y/n]: ")
			fmt.Scanln(&answer)
			if answer == "n" || answer == "N" {
				fmt.Println("Cancelled.")
				return nil
			}
		}

	}

	fmt.Println("Stopping existing daemon (if running)...")
	exec.CommandContext(ctx, "schtasks.exe", "/end", "/tn", "Wingockerd").Run()
	exec.CommandContext(ctx, "taskkill.exe", "/f", "/im", "wingockerd.exe").Run()
	exec.CommandContext(ctx, "sc.exe", "stop", "wingockerd").Run()
	exec.CommandContext(ctx, "sc.exe", "delete", "wingockerd").Run()
	time.Sleep(time.Second)

	fmt.Println()
	fmt.Println("Extracting binaries...")

	if err := os.MkdirAll(chosenInstallDir, 0755); err != nil {
		return fmt.Errorf("create install dir: %w", err)
	}

	files := map[string][]byte{
		"wingocker.exe":   cliExe,
		"wingockerd.exe":  daemonExe,
		"wingocker-agent": agentBin,
	}
	for name, data := range files {
		dest := filepath.Join(chosenInstallDir, name)
		if err := os.WriteFile(dest, data, 0755); err != nil {
			return fmt.Errorf("extract %s: %w", name, err)
		}
		fmt.Printf("  → %s\n", dest)
	}

	cfg := setup.Config{
		DataDir:       chosenDataDir,
		InstallDir:    chosenInstallDir,
		DaemonExePath: filepath.Join(chosenInstallDir, "wingockerd.exe"),
		AgentBinPath:  filepath.Join(chosenInstallDir, "wingocker-agent"),
	}

	return setup.Run(ctx, cfg)
}
