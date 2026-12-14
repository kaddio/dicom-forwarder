package main

import (
	"os"
	"os/exec"
	"runtime"
)

func openBrowser(address string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", address)
	case "darwin":
		cmd = userCommand("open", address)
	default:
		cmd = userCommand("xdg-open", address)
	}
	return cmd.Start()
}

// userCommand runs a command as the person who used sudo, so a browser is not
// started as root.
func userCommand(name string, args ...string) *exec.Cmd {
	if runtime.GOOS != "windows" && os.Geteuid() == 0 {
		if user := os.Getenv("SUDO_USER"); user != "" {
			return exec.Command("sudo", append([]string{"-u", user, name}, args...)...)
		}
	}
	return exec.Command(name, args...)
}
