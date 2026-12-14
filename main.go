package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

var version = "dev"

const defaultURL = "https://app.kaddio.com"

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

func run() int {
	fs := flag.NewFlagSet("kaddio-dicom-forwarder", flag.ContinueOnError)
	token := fs.String("token", envOr("KADDIO_TOKEN", ""), "Kaddio imaging token (env KADDIO_TOKEN)")
	url := fs.String("url", envOr("KADDIO_URL", defaultURL), "Kaddio base URL (env KADDIO_URL)")
	port := fs.Int("port", 11112, "DICOM port to listen on")
	aet := fs.String("aet", envOr("KADDIO_AET", "KADDIO"), "AE title of this receiver")
	spoolDir := fs.String("spool", envOr("KADDIO_SPOOL", defaultSpoolDir()), "spool directory")
	parallel := fs.Int("max-parallel", 2, "number of simultaneous uploads")
	level := fs.String("log-level", envOr("KADDIO_LOG_LEVEL", "info"), "debug, info, warn or error")
	check := fs.Bool("check", false, "verify token and URL, print machine settings and exit")
	showVersion := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(os.Args[1:]); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Println(version)
		return 0
	}
	if *token == "" {
		fmt.Fprintln(os.Stderr, "A token is required: use --token or KADDIO_TOKEN.")
		return 2
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: parseLevel(*level)}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *check {
		message, ok := checkConnection(ctx, *url, *token)
		fmt.Println(message)
		printMachineSettings(*aet, *port)
		if !ok {
			return 1
		}
		return 0
	}

	sp, err := openSpool(*spoolDir)
	if err != nil {
		log.Error("cannot open spool", "dir", *spoolDir, "err", err)
		return 1
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", *port))
	if err != nil {
		log.Error("cannot listen", "port", *port, "err", err)
		return 1
	}
	up := newUploader(*url, *token, sp, *parallel, log)
	server := newSCP(*aet, sp, log)
	log.Info("started", "version", version, "aet", *aet, "port", *port, "url", *url, "token", redactToken(*token), "spool", *spoolDir)
	printMachineSettings(*aet, *port)

	uploadDone := make(chan struct{})
	go func() { up.run(ctx); close(uploadDone) }()
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	if err := server.Serve(ln); err != nil {
		log.Error("server stopped", "err", err)
	}
	log.Info("shutting down")
	server.Shutdown(10 * time.Second)
	<-uploadDone
	return 0
}
