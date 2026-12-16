package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"
)

//go:embed ui.html
var uiPage []byte

const requestHeader = "X-Kaddio-Request"

type ui struct {
	cfg         runConfig
	stateDir    string
	spool       *spool
	uploader    *uploader
	port        int
	setupNeeded bool
	startedAt   time.Time
	reload      func()
	relaunch    func(executable string)
	logs        *logBuffer
	log         *slog.Logger
	problem     string
}

type statusResponse struct {
	Version       string   `json:"version"`
	StartedAt     string   `json:"startedAt"`
	URL           string   `json:"url"`
	AET           string   `json:"aet"`
	Port          int      `json:"port"`
	Parallel      int      `json:"maxParallel"`
	LogLevel      string   `json:"logLevel"`
	Spool         string   `json:"spool"`
	UIPort        int      `json:"uiPort"`
	AllowedIPs    string   `json:"allowedIps"`
	MaxBackoff    int      `json:"maxBackoff"`
	TokenPrefix   string   `json:"tokenPrefix"`
	Addresses     []string `json:"addresses"`
	Queued        int      `json:"queued"`
	RejectedFiles int      `json:"rejectedFiles"`
	Received      int64    `json:"received"`
	LastReceived  string   `json:"lastReceived"`
	Uploaded      int64    `json:"uploaded"`
	LastSuccess   string   `json:"lastSuccess"`
	LastError     string   `json:"lastError"`
	Paused        bool     `json:"paused"`
	HasSavedEdits bool     `json:"hasSavedEdits"`
	SetupNeeded   bool     `json:"setupNeeded"`
	Problem       string   `json:"problem"`
	Autostart     bool     `json:"autostart"`
	CanAutostart  bool     `json:"canAutostart"`
	ForeignHost   string   `json:"foreignHost"`
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func (u *ui) status() statusResponse {
	queued, _ := u.spool.queued()
	stats := u.uploader.stats()
	var lastReceived time.Time
	if nanos := u.spool.lastStored.Load(); nanos > 0 {
		lastReceived = time.Unix(0, nanos)
	}
	_, saved := readSavedSettingsIfAny(u.stateDir)
	tokenPrefix := ""
	if u.cfg.token != "" {
		tokenPrefix = redactToken(u.cfg.token)
	}
	return statusResponse{
		Version: version, StartedAt: formatTime(u.startedAt), URL: u.cfg.url, AET: u.cfg.aet,
		Port: u.cfg.port, Parallel: u.cfg.parallel, LogLevel: u.cfg.logLevel, Spool: u.cfg.spool,
		UIPort: u.cfg.uiPort, AllowedIPs: u.cfg.allowedIPs,
		MaxBackoff: u.cfg.maxBackoff, TokenPrefix: tokenPrefix, Addresses: localIPv4Addresses(),
		Queued: len(queued), RejectedFiles: len(u.spool.rejectedFiles()),
		Received: u.spool.received.Load(), LastReceived: formatTime(lastReceived),
		Uploaded: stats.Uploaded, LastSuccess: formatTime(stats.LastSuccess),
		LastError: stats.LastError, Paused: stats.Paused, HasSavedEdits: saved,
		SetupNeeded: u.setupNeeded, Problem: u.problem, Autostart: autostartEnabled(), CanAutostart: canAutostart(), ForeignHost: urlWarning(u.cfg.url),
	}
}

func readSavedSettingsIfAny(spoolDir string) (map[string]string, bool) {
	values := readSavedSettings(spoolDir)
	for _, def := range settingDefs {
		if _, present := values[def.env]; present {
			return values, true
		}
	}
	return values, false
}

func (u *ui) hostAllowed(r *http.Request) bool {
	host := strings.ToLower(r.Host)
	for _, allowed := range []string{"127.0.0.1", "localhost", "[::1]"} {
		if host == fmt.Sprintf("%s:%d", allowed, u.port) {
			return true
		}
	}
	return false
}

func (u *ui) authorised(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	return r.Header.Get(requestHeader) == "1" && (origin == "" || origin == "http://"+r.Host)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func (u *ui) protected(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		if !u.authorised(r) {
			writeError(w, http.StatusForbidden, "request refused")
			return
		}
		handler(w, r)
	}
}

type settingsRequest struct {
	Token       string `json:"token"`
	URL         string `json:"url"`
	AET         string `json:"aet"`
	LogLevel    string `json:"logLevel"`
	Spool       string `json:"spool"`
	AllowedIPs  string `json:"allowedIps"`
	Port        int    `json:"port"`
	MaxParallel int    `json:"maxParallel"`
	UIPort      int    `json:"uiPort"`
	MaxBackoff  int    `json:"maxBackoff"`
}

func (u *ui) nextConfig(body settingsRequest) runConfig {
	next := runConfig{
		token: strings.TrimSpace(body.Token), url: strings.TrimSpace(body.URL),
		aet: strings.TrimSpace(body.AET), logLevel: strings.TrimSpace(body.LogLevel),
		spool:      strings.TrimSpace(body.Spool),
		allowedIPs: strings.TrimSpace(body.AllowedIPs),
		port:       body.Port, parallel: body.MaxParallel, uiPort: body.UIPort, maxBackoff: body.MaxBackoff,
	}
	if next.token == "" {
		next.token = u.cfg.token
	}
	if next.spool == "" {
		next.spool = u.cfg.spool
	}
	return next
}

func (u *ui) handleSettings(w http.ResponseWriter, r *http.Request) {
	var body settingsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	next := u.nextConfig(body)
	if err := validateRunConfig(next); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := checkWritableDir(next.spool); err != nil {
		writeError(w, http.StatusBadRequest, "cannot use the spool folder: "+err.Error())
		return
	}
	if err := writeSavedSettings(u.stateDir, next.saved()); err != nil {
		writeError(w, http.StatusInternalServerError, "cannot save settings: "+err.Error())
		return
	}
	u.log.Info("settings changed from the web interface", "url", next.url, "port", next.port, "aet", next.aet, "uiPort", next.uiPort)
	port := next.uiPort
	if next.uiPort == u.cfg.uiPort {
		port = u.port
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "uiPort": port})
	u.reloadSoon()
}

func (u *ui) handleReset(w http.ResponseWriter, _ *http.Request) {
	if err := clearSavedSettings(u.stateDir); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	u.reloadSoon()
}

func (u *ui) reloadSoon() {
	go func() {
		time.Sleep(300 * time.Millisecond)
		u.reload()
	}()
}

func (u *ui) handleCheck(w http.ResponseWriter, r *http.Request) {
	var body settingsRequest
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
	target, token := strings.TrimSpace(body.URL), strings.TrimSpace(body.Token)
	if target == "" {
		target = u.cfg.url
	}
	if token == "" {
		token = u.cfg.token
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	message, ok := checkConnection(ctx, target, token)
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "message": message})
}

func (u *ui) handleRetryRejected(w http.ResponseWriter, _ *http.Request) {
	moved, err := u.spool.requeueRejected()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"requeued": moved})
}

func (u *ui) handleLogs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"text": u.logs.text()})
}

func (u *ui) handleAutostart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if !canAutostart() {
		writeError(w, http.StatusConflict, "the system service already starts the program")
		return
	}
	if err := setAutostart(body.Enabled); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": body.Enabled})
}

func (u *ui) handleUpdateCheck(w http.ResponseWriter, _ *http.Request) {
	latest, err := latestVersion(&http.Client{Timeout: 20 * time.Second})
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"current": version, "latest": latest, "newer": version == "dev" || isNewerVersion(latest, version)})
}

func (u *ui) handleUpdate(w http.ResponseWriter, _ *http.Request) {
	client := &http.Client{Timeout: 5 * time.Minute}
	latest, err := latestVersion(client)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if version != "dev" && !isNewerVersion(latest, version) {
		writeJSON(w, http.StatusOK, map[string]any{"updated": false, "latest": latest})
		return
	}
	executable, err := installLatest(client, latest)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "update failed: "+err.Error())
		return
	}
	u.log.Info("updated from the web interface, restarting", "from", version, "to", latest)
	writeJSON(w, http.StatusOK, map[string]any{"updated": true, "latest": latest})
	if u.relaunch != nil {
		go func() {
			time.Sleep(500 * time.Millisecond)
			u.relaunch(executable)
		}()
	}
}

func (u *ui) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(uiPage)
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, u.status())
	})
	mux.HandleFunc("/api/settings", u.protected(u.handleSettings))
	mux.HandleFunc("/api/settings/reset", u.protected(u.handleReset))
	mux.HandleFunc("/api/check", u.protected(u.handleCheck))
	mux.HandleFunc("/api/retry-rejected", u.protected(u.handleRetryRejected))
	mux.HandleFunc("/api/autostart", u.protected(u.handleAutostart))
	mux.HandleFunc("/api/logs", u.protected(u.handleLogs))
	mux.HandleFunc("/api/update-check", u.protected(u.handleUpdateCheck))
	mux.HandleFunc("/api/update", u.protected(u.handleUpdate))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !u.hostAllowed(r) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self' 'unsafe-inline'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		mux.ServeHTTP(w, r)
	})
}

func (u *ui) serve(ctx context.Context, ln net.Listener) {
	server := &http.Server{Handler: u.handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	if err := server.Serve(ln); err != nil && err != http.ErrServerClosed {
		u.log.Warn("web interface stopped", "err", err)
	}
}
