package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type step struct {
	description string
	preview     string
	run         func() error
}

func serviceSpoolDir(requested string) string {
	if requested != defaultSpoolDir() {
		return requested
	}
	switch runtime.GOOS {
	case "linux":
		return "/var/lib/" + serviceName
	case "darwin":
		return "/Library/Application Support/KaddioDicomForwarder"
	}
	return requested
}

func installedExecutable() string {
	switch runtime.GOOS {
	case "windows":
		base := os.Getenv("ProgramFiles")
		if base == "" {
			base = `C:\Program Files`
		}
		return filepath.Join(base, "KaddioDicomForwarder", serviceName+".exe")
	default:
		return "/usr/local/bin/" + serviceName
	}
}

func windowsDataDir() string {
	base := os.Getenv("ProgramData")
	if base == "" {
		base = `C:\ProgramData`
	}
	return filepath.Join(base, "KaddioDicomForwarder")
}

func writeFileStep(path, content string, mode os.FileMode) step {
	return step{
		description: fmt.Sprintf("write %s (mode %o)", path, mode),
		preview:     content,
		run: func() error {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(path, []byte(content), mode); err != nil {
				return err
			}
			return os.Chmod(path, mode)
		},
	}
}

func copyBinaryStep(destination string) step {
	return step{
		description: "copy this program to " + destination,
		run: func() error {
			source, err := os.Executable()
			if err != nil {
				return err
			}
			if filepath.Clean(source) == filepath.Clean(destination) {
				return nil
			}
			if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
				return err
			}
			in, err := os.Open(source)
			if err != nil {
				return err
			}
			defer in.Close()
			tmp := destination + ".new"
			out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, in); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
			return os.Rename(tmp, destination)
		},
	}
}

func commandStep(ignoreFailure bool, name string, args ...string) step {
	return step{
		description: "run " + name + " " + strings.Join(args, " "),
		run: func() error {
			output, err := exec.Command(name, args...).CombinedOutput()
			if err != nil && !ignoreFailure {
				return fmt.Errorf("%s failed: %v: %s", name, err, strings.TrimSpace(string(output)))
			}
			return nil
		},
	}
}

func removeStep(path string) step {
	return step{
		description: "remove " + path,
		run: func() error {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
			return nil
		},
	}
}

func installSteps(s serviceSettings) ([]step, error) {
	executable := installedExecutable()
	switch runtime.GOOS {
	case "linux":
		return []step{
			copyBinaryStep(executable),
			writeFileStep(systemdEnvPath, renderEnvFile(s), 0o600),
			writeFileStep(systemdUnitPath, renderSystemdUnit(executable), 0o644),
			commandStep(false, "systemctl", "daemon-reload"),
			commandStep(false, "systemctl", "enable", "--now", serviceName),
			commandStep(false, "systemctl", "restart", serviceName),
		}, nil
	case "darwin":
		return []step{
			copyBinaryStep(executable),
			commandStep(true, "launchctl", "bootout", "system/"+launchdLabel),
			writeFileStep(launchdPlistPath, renderLaunchdPlist(executable, s), 0o600),
			commandStep(false, "launchctl", "bootstrap", "system", launchdPlistPath),
			commandStep(false, "launchctl", "enable", "system/"+launchdLabel),
		}, nil
	case "windows":
		folder := windowsDataDir()
		taskFile := filepath.Join(folder, "task.xml")
		return []step{
			copyBinaryStep(executable),
			{
				description: "create " + folder,
				run:         func() error { return os.MkdirAll(folder, 0o755) },
			},
			commandStep(false, "icacls", folder, "/inheritance:r", "/grant:r", "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F"),
			{
				description: "write " + taskFile,
				run: func() error {
					return os.WriteFile(taskFile, encodeUTF16WithBOM(renderWindowsTaskXML(executable)), 0o600)
				},
			},
			commandStep(false, "schtasks", "/Create", "/TN", windowsTaskName, "/XML", taskFile, "/F"),
			commandStep(true, "netsh", "advfirewall", "firewall", "add", "rule",
				"name="+windowsTaskName, "dir=in", "action=allow", "protocol=TCP",
				"program="+executable),
			commandStep(false, "schtasks", "/Run", "/TN", windowsTaskName),
			removeStep(taskFile),
		}, nil
	}
	return nil, fmt.Errorf("automatic start is not supported on %s", runtime.GOOS)
}

func uninstallSteps() ([]step, error) {
	switch runtime.GOOS {
	case "linux":
		return []step{
			commandStep(true, "systemctl", "disable", "--now", serviceName),
			removeStep(systemdUnitPath),
			removeStep(systemdEnvPath),
			commandStep(true, "systemctl", "daemon-reload"),
		}, nil
	case "darwin":
		return []step{
			commandStep(true, "launchctl", "bootout", "system/"+launchdLabel),
			removeStep(launchdPlistPath),
		}, nil
	case "windows":
		return []step{
			commandStep(true, "schtasks", "/End", "/TN", windowsTaskName),
			commandStep(false, "schtasks", "/Delete", "/TN", windowsTaskName, "/F"),
			commandStep(true, "netsh", "advfirewall", "firewall", "delete", "rule", "name="+windowsTaskName),
		}, nil
	}
	return nil, fmt.Errorf("automatic start is not supported on %s", runtime.GOOS)
}

func isPrivileged() bool {
	if runtime.GOOS == "windows" {
		return exec.Command("net", "session").Run() == nil
	}
	return os.Geteuid() == 0
}

func runSteps(steps []step, dryRun bool) int {
	if !dryRun && !isPrivileged() {
		fmt.Fprintln(os.Stderr, "Administrator rights are needed: run with sudo, or from an Administrator PowerShell.")
		return 1
	}
	return runStepsWithoutAdmin(steps, dryRun)
}

func runStepsWithoutAdmin(steps []step, dryRun bool) int {
	for _, s := range steps {
		fmt.Println("-", s.description)
		if dryRun {
			if s.preview != "" {
				fmt.Println(indent(s.preview))
			}
			continue
		}
		if err := s.run(); err != nil {
			fmt.Fprintf(os.Stderr, "failed: %v\n", err)
			return 1
		}
	}
	return 0
}

func indent(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, line := range lines {
		lines[i] = "    " + line
	}
	return strings.Join(lines, "\n")
}

func runServiceCommand(command string, args []string) int {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "print what would be done without changing anything")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	var steps []step
	var err error
	if command == "uninstall-service" {
		steps, err = uninstallSteps()
	} else {
		steps, err = installSteps(serviceSettings{spool: serviceSpoolDir(defaultSpoolDir())})
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	code := runSteps(steps, *dryRun)
	if code == 0 && command == "install-service" && !*dryRun {
		address := webAddress(defaultUIPort)
		fmt.Println("Installed. The forwarder starts automatically at boot.")
		fmt.Printf("Finish the setup on the web page: %s\n", address)
		offerToOpen(address)
	}
	return code
}

func offerToOpen(address string) {
	if !isInteractive() {
		return
	}
	fmt.Print("Open the web interface in your browser now? [Y/n] ")
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	answer = strings.ToLower(strings.TrimSpace(answer))
	if answer != "" && answer != "y" && answer != "yes" && answer != "j" && answer != "ja" {
		return
	}
	time.Sleep(2 * time.Second)
	if err := openBrowser(address); err != nil {
		fmt.Println("Could not open the browser, open the address above yourself.")
	}
}
