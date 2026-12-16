package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const releasesURL = "https://github.com/kaddio/dicom-forwarder/releases"

var updateBaseURL = releasesURL

func parseVersion(text string) [3]int {
	var parts [3]int
	for i, field := range strings.SplitN(strings.TrimPrefix(strings.TrimSpace(text), "v"), ".", 3) {
		digits := field
		if cut := strings.IndexFunc(field, func(r rune) bool { return r < '0' || r > '9' }); cut >= 0 {
			digits = field[:cut]
		}
		parts[i], _ = strconv.Atoi(digits)
	}
	return parts
}

func isNewerVersion(candidate, current string) bool {
	a, b := parseVersion(candidate), parseVersion(current)
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func latestVersion(client *http.Client) (string, error) {
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := noRedirect.Get(updateBaseURL + "/latest")
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	location := response.Header.Get("Location")
	index := strings.LastIndex(location, "/tag/")
	if index < 0 {
		return "", fmt.Errorf("could not read the latest version (HTTP %d)", response.StatusCode)
	}
	return location[index+len("/tag/"):], nil
}

func releaseAssetName() string {
	name := fmt.Sprintf("%s-%s-%s", serviceName, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

func checksumFor(sums, asset string) string {
	for _, line := range strings.Split(sums, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == asset {
			return fields[0]
		}
	}
	return ""
}

func download(client *http.Client, url string, destination io.Writer) error {
	response, err := client.Get(url)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("download of %s failed (HTTP %d)", url, response.StatusCode)
	}
	_, err = io.Copy(destination, response.Body)
	return err
}

func downloadVerified(client *http.Client, tag, directory string) (string, error) {
	asset := releaseAssetName()
	base := fmt.Sprintf("%s/download/%s", updateBaseURL, tag)
	var sums strings.Builder
	if err := download(client, base+"/SHA256SUMS", &sums); err != nil {
		return "", err
	}
	expected := checksumFor(sums.String(), asset)
	if expected == "" {
		return "", fmt.Errorf("no checksum found for %s", asset)
	}
	file, err := os.CreateTemp(directory, serviceName+".new-*")
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	err = download(client, base+"/"+asset, io.MultiWriter(file, hash))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil && hex.EncodeToString(hash.Sum(nil)) != expected {
		err = fmt.Errorf("checksum mismatch, the update was not installed")
	}
	if err == nil {
		err = os.Chmod(file.Name(), 0o755)
	}
	if err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

func installLatest(client *http.Client, tag string) (string, error) {
	executable, err := os.Executable()
	if err == nil {
		executable, err = filepath.EvalSymlinks(executable)
	}
	if err != nil {
		return "", err
	}
	downloaded, err := downloadVerified(client, tag, filepath.Dir(executable))
	if err != nil {
		return "", err
	}
	if err := replaceExecutable(executable, downloaded); err != nil {
		os.Remove(downloaded)
		return "", fmt.Errorf("could not replace the program: %w", err)
	}
	return executable, nil
}

func restartAfterUpdate(executable string) error {
	plist, _, _ := autostartPaths()
	if _, err := os.Stat(plist); runtime.GOOS == "darwin" && err == nil {
		if exec.Command("launchctl", "kickstart", "-k", "gui/"+strconv.Itoa(os.Getuid())+"/"+launchdLabel).Run() == nil {
			return nil
		}
	}
	port := runningUIPort(dataDir())
	if !isListening(port) {
		return nil
	}
	if err := stopRunningStep().run(); err != nil {
		return err
	}
	for i := 0; i < 20 && isListening(port); i++ {
		time.Sleep(250 * time.Millisecond)
	}
	return startDetachedStep(executable, port).run()
}

func runUpdate(args []string) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	checkOnly := fs.Bool("check", false, "only report whether a newer version exists")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	latest, err := latestVersion(client)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if version != "dev" && !isNewerVersion(latest, version) {
		fmt.Printf("Already up to date (%s).\n", version)
		return 0
	}
	fmt.Printf("New version available: %s (you have %s).\n", latest, version)
	if *checkOnly {
		return 0
	}
	fmt.Printf("Downloading %s ...\n", releaseAssetName())
	executable, err := installLatest(client, latest)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if os.IsPermission(err) {
			fmt.Fprintln(os.Stderr, "No permission to write next to the program. Run the update with sudo, or from an Administrator PowerShell.")
		}
		return 1
	}
	fmt.Printf("Updated to %s.\n", latest)
	if systemServiceInstalled() {
		fmt.Println("A system service is installed: restart it (sudo systemctl restart kaddio-dicom-forwarder, or reinstall it with install-service).")
		return 0
	}
	if err := restartAfterUpdate(executable); err != nil {
		fmt.Fprintln(os.Stderr, "Updated, but could not restart the program:", err)
		return 1
	}
	return 0
}
