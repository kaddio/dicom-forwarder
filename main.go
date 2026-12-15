package main

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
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
		return fmt.Sprintf("%s answered 404. Check --url and that imaging is enabled.", u.endpoint), false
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

func randomAccessCode() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	random := make([]byte, 8)
	_, _ = rand.Read(random)
	code := make([]byte, len(random))
	for i, b := range random {
		code[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(code)
}

func configFromFlags(cfg settings) runConfig {
	return runConfig{
		token: *cfg.token, url: *cfg.url, aet: *cfg.aet, logLevel: *cfg.logLevel, spool: *cfg.spool,
		uiCode: *cfg.uiCode, allowedIPs: *cfg.allowedIPs,
		port: *cfg.port, parallel: *cfg.parallel, uiPort: *cfg.uiPort, maxBackoff: *cfg.maxBackoff,
	}
}

func run() int {
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "install-service" || args[0] == "uninstall-service") {
		return runServiceCommand(args[0], args[1:])
	}
	if len(args) > 0 && args[0] == "update" {
		return runUpdate(args[1:])
	}
	if len(args) > 0 && args[0] == "uninstall" {
		return runUninstall(args[1:])
	}
	if len(args) > 0 && (args[0] == "install-autostart" || args[0] == "uninstall-autostart") {
		return runAutostartCommand(args[0], args[1:])
	}
	if code, handled := loadConfigFromArgs(args); handled {
		return code
	}
	fs := flag.NewFlagSet("kaddio-dicom-forwarder", flag.ContinueOnError)
	cfg := defineSettings(fs)
	check := fs.Bool("check", false, "verify token and URL, print machine settings and exit")
	showVersion := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Println(version)
		return 0
	}
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	base := configFromFlags(cfg)
	app := &application{
		base: base, explicit: explicit, stateDir: base.spool,
		generatedCode: randomAccessCode(), reload: make(chan struct{}, 1), logs: &logBuffer{},
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for {
		if !app.explicit["ui-code"] && app.base.uiCode == "" {
			ensureAccessCode(app.stateDir)
		}
		effective := applySavedSettings(app.base, app.explicit, readSavedSettings(app.stateDir))
		if *check {
			if effective.token == "" {
				fmt.Fprintln(os.Stderr, "A token is required: use --token, KADDIO_TOKEN or --config.")
				return 2
			}
			message, ok := checkConnection(ctx, effective.url, effective.token)
			fmt.Println(message)
			printMachineSettings(effective.aet, effective.port)
			if !ok {
				return 1
			}
			return 0
		}
		if effective.token == "" && effective.uiPort == 0 {
			fmt.Fprintln(os.Stderr, "A token is required: use --token, KADDIO_TOKEN or --config.")
			return 2
		}
		reload, code := app.serveOnce(ctx, effective)
		if !reload {
			return code
		}
		if executable := app.relaunchPath.Load(); executable != nil {
			return relaunchProcess(*executable)
		}
	}
}

type application struct {
	base          runConfig
	explicit      map[string]bool
	stateDir      string
	generatedCode string
	announced     bool
	reload        chan struct{}
	logs          *logBuffer
	relaunchPath  atomic.Pointer[string]
}

func ensureAccessCode(stateDir string) string {
	saved := readSavedSettings(stateDir)
	if code := saved["KADDIO_UI_CODE"]; len(code) >= 4 {
		return code
	}
	code := randomAccessCode()
	saved["KADDIO_UI_CODE"] = code
	if err := writeSavedSettings(stateDir, saved); err != nil {
		return ""
	}
	return code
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

func webAddress(port int, code string) string {
	address := fmt.Sprintf("http://127.0.0.1:%d/", port)
	if code != "" {
		address += "#code=" + code
	}
	return address
}

func (app *application) announceWebInterface(cfg runConfig, code string) {
	address := webAddress(cfg.uiPort, code)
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

func (app *application) lockedSettings() []string {
	locked := []string{}
	for _, def := range settingDefs {
		if app.explicit[def.flag] {
			locked = append(locked, def.flag)
		}
	}
	sort.Strings(locked)
	return locked
}

func (app *application) serveOnce(parent context.Context, cfg runConfig) (reload bool, exitCode int) {
	log := slog.New(slog.NewTextHandler(io.MultiWriter(os.Stderr, app.logs), &slog.HandlerOptions{Level: parseLevel(cfg.logLevel)}))
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	nets, err := parseAllowedNets(cfg.allowedIPs)
	if err != nil {
		log.Error("invalid allowed IP list", "err", err)
		return false, 2
	}
	sp, err := openSpool(cfg.spool)
	if err != nil {
		log.Error("cannot open spool", "dir", cfg.spool, "err", err)
		return false, 1
	}
	setupNeeded := cfg.token == ""
	var ln net.Listener
	if !setupNeeded {
		ln, err = net.Listen("tcp", fmt.Sprintf(":%d", cfg.port))
		if err != nil {
			log.Error("cannot listen", "port", cfg.port, "err", err)
			return false, 1
		}
	}
	up := newUploader(cfg.url, cfg.token, sp, cfg.parallel, log)
	up.maxBackoff = time.Duration(cfg.maxBackoff) * time.Second
	server := newSCP(cfg.aet, sp, log)
	server.allowedNets = nets
	if setupNeeded {
		log.Warn("no token configured: open the web interface to finish the setup")
	} else {
		log.Info("started", "version", version, "aet", cfg.aet, "port", cfg.port, "url", cfg.url, "token", redactToken(cfg.token), "spool", cfg.spool)
		printMachineSettings(cfg.aet, cfg.port)
	}

	uiDone := make(chan struct{})
	if cfg.uiPort > 0 {
		code := cfg.uiCode
		if code == "" {
			code = app.generatedCode
		}
		web := &ui{
			cfg: cfg, stateDir: app.stateDir, spool: sp, uploader: up, port: cfg.uiPort,
			code: code, setupNeeded: setupNeeded, startedAt: time.Now(), log: log, locked: app.lockedSettings(), logs: app.logs,
			relaunch: func(executable string) {
				app.relaunchPath.Store(&executable)
				app.requestReload()
			},
			reload: app.requestReload,
		}
		app.announceWebInterface(cfg, code)
		go func() { web.serve(ctx); close(uiDone) }()
	} else {
		close(uiDone)
	}

	uploadDone := make(chan struct{})
	if setupNeeded {
		close(uploadDone)
		select {
		case <-app.reload:
			reload = true
		case <-ctx.Done():
		}
		cancel()
		<-uiDone
		return reload && parent.Err() == nil, 0
	}
	go func() { up.run(ctx); close(uploadDone) }()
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
