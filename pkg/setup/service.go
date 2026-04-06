//go:build windows

package setup

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const taskName = "Wingockerd"

func installService(ctx context.Context, daemonExePath, dataDir string, print func(string)) error {

	exec.CommandContext(ctx, "schtasks.exe", "/delete", "/tn", taskName, "/f").Run()

	username := os.Getenv("USERNAME")
	if username == "" {
		username = os.Getenv("USER")
	}
	if username == "" {
		return fmt.Errorf("could not determine current username from environment")
	}

	taskXML := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.3" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Wingocker container runtime daemon</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>%s</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>10</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%s</Command>
      <Arguments>--data-dir "%s"</Arguments>
    </Exec>
  </Actions>
</Task>`, username, daemonExePath, dataDir)

	xmlPath := os.TempDir() + `\wingockerd-task.xml`
	if err := os.WriteFile(xmlPath, []byte(taskXML), 0644); err != nil {
		return fmt.Errorf("write task xml: %w", err)
	}
	defer os.Remove(xmlPath)

	print(fmt.Sprintf("Registering Task Scheduler task %q (runs as %s at logon)...", taskName, username))
	out, err := exec.CommandContext(ctx,
		"schtasks.exe", "/create",
		"/tn", taskName,
		"/xml", xmlPath,
		"/f",
	).CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks create: %w\n%s", err, out)
	}

	print(fmt.Sprintf("Task %q registered. Starting now...", taskName))
	if out, err := exec.CommandContext(ctx, "schtasks.exe", "/run", "/tn", taskName).CombinedOutput(); err != nil {
		return fmt.Errorf("schtasks run: %w\n%s", err, out)
	}

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if daemonReachable() {
			print("Daemon is running.")
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("daemon did not become reachable within 20 seconds")
}

func uninstallService(ctx context.Context, print func(string)) error {
	print(fmt.Sprintf("Stopping task %q...", taskName))
	exec.CommandContext(ctx, "schtasks.exe", "/end", "/tn", taskName).Run()

	exec.CommandContext(ctx, "taskkill.exe", "/f", "/im", "wingockerd.exe").Run()
	time.Sleep(time.Second)

	print(fmt.Sprintf("Removing task %q...", taskName))
	out, err := exec.CommandContext(ctx, "schtasks.exe", "/delete", "/tn", taskName, "/f").CombinedOutput()
	if err != nil && !strings.Contains(string(out), "cannot find") {
		return fmt.Errorf("schtasks delete: %w\n%s", err, out)
	}
	print("Task removed.")
	return nil
}

func daemonReachable() bool {
	_, err := os.Stat(`\\.\pipe\wingocker`)
	return err == nil
}

func addToPath(ctx context.Context, dir string, print func(string)) error {
	script := fmt.Sprintf(`
$dir  = '%s'
$target = [System.EnvironmentVariableTarget]::Machine
$current = [System.Environment]::GetEnvironmentVariable('Path', $target)
$parts = $current -split ';' | Where-Object { $_ -ne '' }
foreach ($p in $parts) {
    if ($p.TrimEnd('\') -ieq $dir.TrimEnd('\')) {
        Write-Host "already_in_path"
        exit 0
    }
}
$new = ($parts + $dir) -join ';'
[System.Environment]::SetEnvironmentVariable('Path', $new, $target)
Write-Host "path_updated"
`, dir)

	out, err := exec.CommandContext(ctx,
		"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script,
	).CombinedOutput()

	output := strings.TrimSpace(string(out))
	if err != nil {
		return fmt.Errorf("update PATH: %w\n%s", err, output)
	}
	if strings.Contains(output, "already_in_path") {
		print(fmt.Sprintf("%s is already in system PATH.", dir))
		return nil
	}
	print(fmt.Sprintf("Added %s to system PATH.", dir))
	print("NOTE: Open a NEW terminal to use wingocker immediately.")
	return nil
}
