//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func stopRunningStep() step {
	return commandStep(true, "pkill", "-f", "(^|/)"+serviceName+"( -.*)?$")
}

func relaunchProcess(executable string) int {
	err := syscall.Exec(executable, os.Args, append(os.Environ(), relaunchedEnv+"=1"))
	fmt.Fprintln(os.Stderr, "could not restart after the update:", err)
	return 1
}

func removeSelfStep(executable string) step {
	return removeStep(executable)
}

func replaceExecutable(destination, replacement string) error {
	return os.Rename(replacement, destination)
}
