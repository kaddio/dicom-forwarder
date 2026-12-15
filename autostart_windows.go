//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 | 0x00000200}
}

func stopRunningStep() step {
	return commandStep(true, "taskkill", "/F", "/IM", serviceName+".exe", "/FI", fmt.Sprintf("PID ne %d", os.Getpid()))
}

func relaunchProcess(executable string) int {
	cmd := exec.Command(executable, os.Args[1:]...)
	cmd.Env = append(os.Environ(), relaunchedEnv+"=1")
	detach(cmd)
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "could not restart after the update:", err)
		return 1
	}
	return 0
}

func removeSelfStep(executable string) step {
	return step{
		description: "remove " + executable + " (right after this program exits)",
		run: func() error {
			cmd := exec.Command("cmd", "/C", fmt.Sprintf("ping -n 3 127.0.0.1 >nul & del /F /Q \"%s\"", executable))
			detach(cmd)
			return cmd.Start()
		},
	}
}

func replaceExecutable(destination, replacement string) error {
	previous := destination + ".old"
	os.Remove(previous)
	if err := os.Rename(destination, previous); err != nil {
		return err
	}
	if err := os.Rename(replacement, destination); err != nil {
		os.Rename(previous, destination)
		return err
	}
	os.Remove(previous)
	return nil
}
