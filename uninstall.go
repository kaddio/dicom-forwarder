package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func countFiles(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	count := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			count++
		}
	}
	return count
}

func waitingFiles(dataDir string) int {
	return countFiles(filepath.Join(dataDir, "queue")) + countFiles(filepath.Join(dataDir, "rejected"))
}

func removeTreeStep(path string) step {
	return step{
		description: "remove " + path,
		run:         func() error { return os.RemoveAll(path) },
	}
}

func systemServiceInstalled() bool {
	for _, path := range []string{systemdUnitPath, launchdPlistPath} {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

func confirmRemoval(dataDir string, waiting int) bool {
	if !isInteractive() {
		return false
	}
	question := fmt.Sprintf("Also remove the saved settings and token in %s?", dataDir)
	if waiting > 0 {
		question = fmt.Sprintf("%d files are still waiting to be uploaded or were rejected. Remove them together with the saved settings and token in %s?", waiting, dataDir)
	}
	fmt.Printf("%s [y/N] ", question)
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes" || answer == "j" || answer == "ja"
}

func runUninstall(args []string) int {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "also remove saved settings, token and waiting files without asking")
	keepData := fs.Bool("keep-data", false, "keep saved settings, token and waiting files")
	dryRun := fs.Bool("dry-run", false, "print what would be done without changing anything")
	spool := fs.String("spool", envOr("KADDIO_SPOOL", defaultSpoolDir()), "folder holding saved settings and waiting files")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	executable, err := os.Executable()
	if err == nil {
		executable, err = filepath.EvalSymlinks(executable)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	steps, err := autostartUninstallSteps()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	steps = append(steps, stopRunningStep())
	if runtime.GOOS == "darwin" {
		home, _ := os.UserHomeDir()
		steps = append(steps, removeStep(filepath.Join(home, "Library", "Logs", serviceName+".log")))
	}
	removeData := false
	if _, statErr := os.Stat(*spool); statErr == nil && !*keepData {
		removeData = *yes || *dryRun || confirmRemoval(*spool, waitingFiles(*spool))
		if removeData {
			steps = append(steps, removeTreeStep(*spool))
		} else {
			fmt.Printf("Keeping %s. Remove it yourself later, or run uninstall again with --yes.\n", *spool)
		}
	}
	steps = append(steps, removeSelfStep(executable))
	if code := runStepsWithoutAdmin(steps, *dryRun); code != 0 {
		return code
	}
	if !*dryRun {
		fmt.Println("Removed.")
	}
	if systemServiceInstalled() {
		fmt.Println("A system service is also installed. Remove it with: sudo kaddio-dicom-forwarder uninstall-service (run it before deleting the program, or use a downloaded copy).")
	}
	return 0
}
