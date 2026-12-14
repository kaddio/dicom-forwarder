package main

import (
	"context"
	"crypto/subtle"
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

const accessCodeHeader = "X-Kaddio-Code"

type ui struct {
	cfg       runConfig
	spoolDir  string
	spool     *spool
	uploader  *uploader
	port      int
	code      string
	startedAt time.Time
	reload    func()
	log       *slog.Logger
	locked    []string
}

type statusResponse struct {
	Version       string   `json:"version"`
	StartedAt     string   `json:"startedAt"`
	URL           string   `json:"url"`
	AET           string   `json:"aet"`
	Port          int      `json:"port"`
	Parallel      int      `json:"maxParallel"`
	LogLevel      string   `json:"logLevel"`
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
	Locked        []string `json:"locked"`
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
	_, saved := readSavedSettingsIfAny(u.spoolDir)
	return statusResponse{
		Version: version, StartedAt: formatTime(u.startedAt), URL: u.cfg.url, AET: u.cfg.aet,
		Port: u.cfg.port, Parallel: u.cfg.parallel, LogLevel: u.cfg.logLevel,
		TokenPrefix: redactToken(u.cfg.token), Addresses: localIPv4Addresses(),
		Queued: len(queued), RejectedFiles: len(u.spool.rejectedFiles()),
		Received: u.spool.received.Load(), LastReceived: formatTime(lastReceived),
		Uploaded: stats.Uploaded, LastSuccess: formatTime(stats.LastSuccess),
		LastError: stats.LastError, Paused: stats.Paused, HasSavedEdits: saved,
		Locked: u.locked,
	}
}

func readSavedSettingsIfAny(spoolDir string) (map[string]string, bool) {
	values := readSavedSettings(spoolDir)
	return values, len(values) > 0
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
	given := r.Header.Get(accessCodeHeader)
	return u.code != "" && subtle.ConstantTimeCompare([]byte(given), []byte(u.code)) == 1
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
			writeError(w, http.StatusUnauthorized, "wrong access code")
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
	Port        int    `json:"port"`
	MaxParallel int    `json:"maxParallel"`
}

func (u *ui) handleSettings(w http.ResponseWriter, r *http.Request) {
	var body settingsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	next := runConfig{
		token: strings.TrimSpace(body.Token), url: strings.TrimSpace(body.URL),
		aet: strings.TrimSpace(body.AET), logLevel: strings.TrimSpace(body.LogLevel),
		port: body.Port, parallel: body.MaxParallel,
	}
	if next.token == "" {
		next.token = u.cfg.token
	}
	if err := validateRunConfig(next, u.port); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := writeSavedSettings(u.spoolDir, next.saved()); err != nil {
		writeError(w, http.StatusInternalServerError, "cannot save settings: "+err.Error())
		return
	}
	u.log.Info("settings changed from the web interface", "url", next.url, "port", next.port, "aet", next.aet)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	u.reloadSoon()
}

func (u *ui) handleReset(w http.ResponseWriter, _ *http.Request) {
	if err := clearSavedSettings(u.spoolDir); err != nil {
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

func (u *ui) serve(ctx context.Context) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", u.port))
	if err != nil {
		u.log.Warn("web interface disabled, cannot listen", "port", u.port, "err", err)
		return
	}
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
