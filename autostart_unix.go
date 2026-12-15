//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func stopRunningStep() step {
	return commandStep(true, "pkill", "-x", serviceName)
}

func removeSelfStep(executable string) step {
	return removeStep(executable)
}

func replaceExecutable(destination, replacement string) error {
	return os.Rename(replacement, destination)
}
