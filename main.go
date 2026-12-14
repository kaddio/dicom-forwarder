package main

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
)

var version = "dev"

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

func run() int {
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "install-service" || args[0] == "uninstall-service") {
		return runServiceCommand(args[0], args[1:])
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
	base := runConfig{
		token: *cfg.token, url: *cfg.url, aet: *cfg.aet, logLevel: *cfg.logLevel,
		port: *cfg.port, parallel: *cfg.parallel,
	}
	app := &application{
		base: base, explicit: explicit, spoolDir: *cfg.spool, uiPort: *cfg.uiPort,
		uiCode: *cfg.uiCode, reload: make(chan struct{}, 1),
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if app.uiPort > 0 && app.uiCode == "" {
		app.uiCode = randomAccessCode()
		app.announceCode = true
	}
	for {
		effective := applySavedSettings(app.base, app.explicit, readSavedSettings(app.spoolDir))
		if effective.token == "" {
			fmt.Fprintln(os.Stderr, "A token is required: use --token, KADDIO_TOKEN or --config.")
			return 2
		}
		if *check {
			message, ok := checkConnection(ctx, effective.url, effective.token)
			fmt.Println(message)
			printMachineSettings(effective.aet, effective.port)
			if !ok {
				return 1
			}
			return 0
		}
		reload, code := app.serveOnce(ctx, effective)
		if !reload {
			return code
		}
	}
}

type application struct {
	base         runConfig
	explicit     map[string]bool
	spoolDir     string
	uiPort       int
	uiCode       string
	announceCode bool
	reload       chan struct{}
}

func (app *application) serveOnce(parent context.Context, cfg runConfig) (reload bool, exitCode int) {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: parseLevel(cfg.logLevel)}))
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	sp, err := openSpool(app.spoolDir)
	if err != nil {
		log.Error("cannot open spool", "dir", app.spoolDir, "err", err)
		return false, 1
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.port))
	if err != nil {
		log.Error("cannot listen", "port", cfg.port, "err", err)
		return false, 1
	}
	up := newUploader(cfg.url, cfg.token, sp, cfg.parallel, log)
	server := newSCP(cfg.aet, sp, log)
	log.Info("started", "version", version, "aet", cfg.aet, "port", cfg.port, "url", cfg.url, "token", redactToken(cfg.token), "spool", app.spoolDir)
	printMachineSettings(cfg.aet, cfg.port)

	uiDone := make(chan struct{})
	if app.uiPort > 0 {
		web := &ui{
			cfg: cfg, spoolDir: app.spoolDir, spool: sp, uploader: up, port: app.uiPort,
			code: app.uiCode, startedAt: time.Now(), log: log, locked: app.lockedSettings(),
			reload: func() {
				select {
				case app.reload <- struct{}{}:
				default:
				}
			},
		}
		if app.announceCode {
			fmt.Printf("Web interface: http://127.0.0.1:%d  access code: %s\n", app.uiPort, app.uiCode)
		} else {
			fmt.Printf("Web interface: http://127.0.0.1:%d\n", app.uiPort)
		}
		go func() { web.serve(ctx); close(uiDone) }()
	} else {
		close(uiDone)
	}

	uploadDone := make(chan struct{})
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

func (app *application) lockedSettings() []string {
	locked := []string{}
	for flagName := range editableFlags {
		if app.explicit[flagName] {
			locked = append(locked, flagName)
		}
	}
	sort.Strings(locked)
	return locked
}
