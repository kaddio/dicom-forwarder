package main

import (
	"fmt"
	"html"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

func autostartPaths() (plist, desktop, startup string) {
	home, _ := os.UserHomeDir()
	plist = filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
	desktop = filepath.Join(home, ".config", "autostart", serviceName+".desktop")
	startup = filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", "Startup", serviceName+".vbs")
	return
}

func legacyStartupPath() string {
	return filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", "Startup", serviceName+".cmd")
}

func renderLaunchAgentPlist(executable, logPath string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, launchdLabel, html.EscapeString(executable), html.EscapeString(logPath))
}

func renderDesktopEntry(executable string) string {
	return fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=Kaddio DICOM forwarder
Exec="%s"
Terminal=false
X-GNOME-Autostart-enabled=true
`, executable)
}

func renderStartupScript(executable string) string {
	return fmt.Sprintf("CreateObject(\"WScript.Shell\").Run \"\"\"%s\"\"\", 0, False\r\n", executable)
}

func isListening(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 500*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func startDetachedStep(executable string, uiPort int) step {
	return step{
		description: "start " + executable + " in the background",
		run: func() error {
			if isListening(uiPort) {
				fmt.Println("  already running, not starting a second copy")
				return nil
			}
			cmd := exec.Command(executable)
			detach(cmd)
			return cmd.Start()
		},
	}
}

func canAutostart() bool {
	return os.Getenv(dataDirEnv) == "" && !systemServiceInstalled()
}

func autostartEnabled() bool {
	plist, desktop, startup := autostartPaths()
	path := map[string]string{"darwin": plist, "linux": desktop, "windows": startup}[runtime.GOOS]
	_, err := os.Stat(path)
	return path != "" && err == nil
}

func currentExecutable() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(executable)
}

func autostartFileStep(executable string) (step, error) {
	plist, desktop, startup := autostartPaths()
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		logPath := filepath.Join(home, "Library", "Logs", serviceName+".log")
		return writeFileStep(plist, renderLaunchAgentPlist(executable, logPath), 0o644), nil
	case "linux":
		return writeFileStep(desktop, renderDesktopEntry(executable), 0o644), nil
	case "windows":
		return writeFileStep(startup, renderStartupScript(executable), 0o644), nil
	}
	return step{}, fmt.Errorf("start at login is not supported on %s", runtime.GOOS)
}

func setAutostart(enabled bool) error {
	if !enabled {
		plist, desktop, startup := autostartPaths()
		paths := map[string][]string{"darwin": {plist}, "linux": {desktop}, "windows": {startup, legacyStartupPath()}}
		for _, path := range paths[runtime.GOOS] {
			if err := removeStep(path).run(); err != nil {
				return err
			}
		}
		return nil
	}
	executable, err := currentExecutable()
	if err != nil {
		return err
	}
	write, err := autostartFileStep(executable)
	if err != nil {
		return err
	}
	return write.run()
}

func autostartInstallSteps(executable string, uiPort int) ([]step, error) {
	plist, desktop, startup := autostartPaths()
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		domain := "gui/" + strconv.Itoa(os.Getuid())
		logPath := filepath.Join(home, "Library", "Logs", serviceName+".log")
		return []step{
			commandStep(true, "launchctl", "bootout", domain+"/"+launchdLabel),
			writeFileStep(plist, renderLaunchAgentPlist(executable, logPath), 0o644),
			commandStep(false, "launchctl", "bootstrap", domain, plist),
		}, nil
	case "linux":
		return []step{
			writeFileStep(desktop, renderDesktopEntry(executable), 0o644),
			startDetachedStep(executable, uiPort),
		}, nil
	case "windows":
		return []step{
			removeStep(legacyStartupPath()),
			writeFileStep(startup, renderStartupScript(executable), 0o644),
			startDetachedStep(executable, uiPort),
		}, nil
	}
	return nil, fmt.Errorf("start at login is not supported on %s", runtime.GOOS)
}

func autostartUninstallSteps() ([]step, error) {
	plist, desktop, startup := autostartPaths()
	switch runtime.GOOS {
	case "darwin":
		return []step{
			commandStep(true, "launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+launchdLabel),
			removeStep(plist),
		}, nil
	case "linux":
		return []step{removeStep(desktop)}, nil
	case "windows":
		return []step{removeStep(startup), removeStep(legacyStartupPath())}, nil
	}
	return nil, fmt.Errorf("start at login is not supported on %s", runtime.GOOS)
}

func runAutostartCommand(command string, args []string) int {
	dryRun := len(args) > 0 && args[0] == "--dry-run"
	var steps []step
	var err error
	if command == "uninstall-autostart" {
		steps, err = autostartUninstallSteps()
	} else {
		var executable string
		if executable, err = os.Executable(); err == nil {
			executable, err = filepath.EvalSymlinks(executable)
		}
		if err == nil {
			steps, err = autostartInstallSteps(executable, runningUIPort(dataDir()))
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if code := runStepsWithoutAdmin(steps, dryRun); code != 0 {
		return code
	}
	if command == "install-autostart" && !dryRun {
		fmt.Println("Installed. The forwarder now starts when you log in, and is running now.")
		fmt.Printf("\nWeb interface: %s\n\n", linkText(webAddress(runningUIPort(dataDir()))))
	}
	return 0
}
