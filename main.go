package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

var version = "dev"

const relaunchedEnv = "KADDIO_RELAUNCHED"

const defaultURL = "https://api.kaddio.com"

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func redactToken(token string) string {
	if len(token) <= 4 {
		return "****"
	}
	return token[:4] + "…"
}

func defaultSpoolDir() string {
	if runtime.GOOS == "windows" {
		if pd := os.Getenv("ProgramData"); pd != "" {
			return filepath.Join(pd, "KaddioDicomForwarder")
		}
	}
	if dir, err := os.UserCacheDir(); err == nil {
		return filepath.Join(dir, "kaddio-dicom-forwarder")
	}
	return filepath.Join(os.TempDir(), "kaddio-dicom-forwarder")
}

func localIPv4Addresses() []string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && !ipnet.IP.IsLoopback() {
			if v4 := ipnet.IP.To4(); v4 != nil {
				out = append(out, v4.String())
			}
		}
	}
	return out
}

func parseLevel(s string) slog.Level {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// checkConnection posts an empty body: an authorised token gets 400 ("no DICOM
// instances"), a bad token gets 401.
func checkConnection(ctx context.Context, baseURL, token string) (string, bool) {
	u := newUploader(baseURL, token, nil, 1, slog.Default())
	u.client.Timeout = 20 * time.Second
	status, err := u.post(ctx, strings.NewReader(""), 0)
	switch {
	case err != nil:
		return fmt.Sprintf("Cannot reach %s: %v", u.endpoint, err), false
	case status == http.StatusBadRequest:
		return "Kaddio is reachable and the token is accepted.", true
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fmt.Sprintf("Kaddio is reachable but rejected the token (status %d).", status), false
	case status == http.StatusNotFound:
		return fmt.Sprintf("%s answered 404. Check the Kaddio address and that imaging is enabled.", u.endpoint), false
	default:
		return fmt.Sprintf("Unexpected answer %d from %s.", status, u.endpoint), false
	}
}

func printMachineSettings(aet string, port int) {
	fmt.Println("Enter these DICOM destination settings in the modality:")
	ips := localIPv4Addresses()
	if len(ips) == 0 {
		fmt.Println("  Host/IP:   (no network address found)")
	}
	for _, ip := range ips {
		fmt.Printf("  Host/IP:   %s\n", ip)
	}
	fmt.Printf("  Port:      %d\n", port)
	fmt.Printf("  AE title:  %s\n", aet)
}

func main() {
	os.Exit(run())
}

const usage = `Settings are made on the web page that opens when the program runs.

Commands:
  (none)              run the forwarder
  install-autostart   start when you log in
  uninstall-autostart stop starting when you log in
  install-service     run as a system service (needs administrator rights)
  uninstall-service   remove the system service
  update [--check]    install the latest release
  uninstall           remove the program
  --version           print the version
`

func run() int {
	args := os.Args[1:]
	if len(args) > 0 {
		switch args[0] {
		case "install-service", "uninstall-service":
			return runServiceCommand(args[0], args[1:])
		case "update":
			return runUpdate(args[1:])
		case "uninstall":
			return runUninstall(args[1:])
		case "install-autostart", "uninstall-autostart":
			return runAutostartCommand(args[0], args[1:])
		case "--version", "-version", "version":
			fmt.Println(version)
			return 0
		case "help", "--help", "-help", "-h":
			fmt.Print(usage)
			return 0
		}
		fmt.Fprintln(os.Stderr, "Ignoring the command line arguments: settings are made on the web page.")
	}
	app := &application{stateDir: dataDir(), reload: make(chan struct{}, 1), logs: &logBuffer{}}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for {
		base := defaultRunConfig()
		base.spool = app.stateDir
		reload, code := app.serveOnce(ctx, applySavedSettings(base, readSavedSettings(app.stateDir)))
		if !reload {
			return code
		}
		if executable := app.relaunchPath.Load(); executable != nil {
			return relaunchProcess(*executable)
		}
	}
}

type application struct {
	stateDir     string
	announced    bool
	reload       chan struct{}
	logs         *logBuffer
	relaunchPath atomic.Pointer[string]
}

func isInteractive() bool {
	in, errIn := os.Stdin.Stat()
	out, errOut := os.Stdout.Stat()
	return errIn == nil && errOut == nil && in.Mode()&os.ModeCharDevice != 0 && out.Mode()&os.ModeCharDevice != 0
}

func linkText(address string) string {
	if !isInteractive() || os.Getenv("TERM") == "dumb" || os.Getenv("NO_COLOR") != "" {
		return address
	}
	return "\x1b]8;;" + address + "\x1b\\" + address + "\x1b]8;;\x1b\\"
}

func webAddress(port int) string {
	return fmt.Sprintf("http://127.0.0.1:%d/", port)
}

func (app *application) announceWebInterface(port int) {
	address := webAddress(port)
	fmt.Printf("\nWeb interface: %s\n\n", linkText(address))
	if !app.announced && os.Getenv(relaunchedEnv) == "" {
		if err := openBrowser(address); err != nil {
			fmt.Println("Could not open the browser, open the address above yourself.")
		}
	}
	app.announced = true
}

func (app *application) requestReload() {
	select {
	case app.reload <- struct{}{}:
	default:
	}
}

func listenForWebInterface(preferred, dicomPort int) (net.Listener, int, error) {
	var lastError error
	for port := preferred; port < preferred+20 && port <= 65535; port++ {
		if port == dicomPort {
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			return ln, port, nil
		}
		lastError = err
	}
	return nil, 0, fmt.Errorf("no free port from %d: %v", preferred, lastError)
}

func (app *application) serveOnce(parent context.Context, cfg runConfig) (reload bool, exitCode int) {
	log := slog.New(slog.NewTextHandler(io.MultiWriter(os.Stderr, app.logs), &slog.HandlerOptions{Level: parseLevel(cfg.logLevel)}))
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	problem := ""
	sp, err := openSpool(cfg.spool)
	if err != nil {
		problem = fmt.Sprintf("cannot use the spool folder %s: %v", cfg.spool, err)
		if sp, err = openSpool(app.stateDir); err != nil {
			log.Error("cannot open the data folder", "dir", app.stateDir, "err", err)
			return false, 1
		}
	}
	nets, err := parseAllowedNets(cfg.allowedIPs)
	if err != nil {
		problem = "invalid allowed IP list: " + err.Error()
	}
	setupNeeded := cfg.token == ""
	if !setupNeeded {
		if err := validateUploadURL(cfg.url); err != nil {
			problem = err.Error()
		}
	}
	var ln net.Listener
	if !setupNeeded && problem == "" {
		if ln, err = net.Listen("tcp", fmt.Sprintf(":%d", cfg.port)); err != nil {
			problem = fmt.Sprintf("cannot listen on port %d: %v", cfg.port, err)
		}
	}
	webListener, webPort, err := listenForWebInterface(cfg.uiPort, cfg.port)
	if err != nil {
		log.Error("cannot open the web interface", "err", err)
		return false, 1
	}
	if err := os.WriteFile(filepath.Join(app.stateDir, uiPortFile), []byte(strconv.Itoa(webPort)), 0o644); err != nil {
		log.Warn("cannot record the web interface port", "err", err)
	}
	up := newUploader(cfg.url, cfg.token, sp, cfg.parallel, log)
	up.maxBackoff = time.Duration(cfg.maxBackoff) * time.Second
	switch {
	case problem != "":
		log.Error("not receiving: open the web interface and correct the settings", "problem", problem)
	case setupNeeded:
		log.Warn("no token configured: open the web interface to finish the setup")
	default:
		log.Info("started", "version", version, "aet", cfg.aet, "port", cfg.port, "url", cfg.url, "token", redactToken(cfg.token), "spool", cfg.spool)
		printMachineSettings(cfg.aet, cfg.port)
	}

	web := &ui{
		cfg: cfg, stateDir: app.stateDir, spool: sp, uploader: up, port: webPort,
		setupNeeded: setupNeeded, problem: problem, startedAt: time.Now(), log: log, logs: app.logs,
		relaunch: func(executable string) {
			app.relaunchPath.Store(&executable)
			app.requestReload()
		},
		reload: app.requestReload,
	}
	uiDone := make(chan struct{})
	app.announceWebInterface(webPort)
	go func() { web.serve(ctx, webListener); close(uiDone) }()

	uploadDone := make(chan struct{})
	if !setupNeeded && validateUploadURL(cfg.url) == nil {
		go func() { up.run(ctx); close(uploadDone) }()
	} else {
		close(uploadDone)
	}
	if ln == nil {
		select {
		case <-app.reload:
			reload = true
		case <-ctx.Done():
		}
		cancel()
		<-uploadDone
		<-uiDone
		return reload && parent.Err() == nil, 0
	}
	server := newSCP(cfg.aet, sp, log)
	server.allowedNets = nets
	go func() {
		select {
		case <-app.reload:
			reload = true
		case <-ctx.Done():
		}
		cancel()
		_ = ln.Close()
	}()
	if err := server.Serve(ln); err != nil {
		log.Error("server stopped", "err", err)
	}
	log.Info("shutting down")
	server.Shutdown(10 * time.Second)
	<-uploadDone
	<-uiDone
	return reload && parent.Err() == nil, 0
}
