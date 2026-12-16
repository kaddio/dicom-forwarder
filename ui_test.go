package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestUI(t *testing.T) (*ui, *atomic.Int32) {
	t.Helper()
	dir := t.TempDir()
	sp, err := openSpool(dir)
	if err != nil {
		t.Fatal(err)
	}
	reloads := &atomic.Int32{}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	cfg := runConfig{token: "tok-secret-1", url: "https://api.kaddio.com", aet: "KADDIO", logLevel: "info", port: 11112, parallel: 2, spool: dir, uiPort: 8080, maxBackoff: 300}
	return &ui{
		cfg: cfg, stateDir: dir, spool: sp, uploader: newUploader(cfg.url, cfg.token, sp, 2, log),
		port: 8080, startedAt: time.Now(), log: log,
		reload: func() { reloads.Add(1) },
	}, reloads
}

func do(t *testing.T, u *ui, method, path, host, code string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "http://"+host+path, reader)
	req.Host = host
	if code != "" {
		req.Header.Set(requestHeader, "1")
	}
	rec := httptest.NewRecorder()
	u.handler().ServeHTTP(rec, req)
	return rec
}

func TestStatusIsPublicOnLocalhostAndHidesTheToken(t *testing.T) {
	u, _ := newTestUI(t)
	rec := do(t, u, "GET", "/api/status", "127.0.0.1:8080", "", nil)
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "tok-secret-1") {
		t.Fatal("full token leaked in status")
	}
	var status statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil || status.AET != "KADDIO" || status.Port != 11112 {
		t.Fatalf("unexpected status %+v err=%v", status, err)
	}
}

func TestPageIsServed(t *testing.T) {
	u, _ := newTestUI(t)
	rec := do(t, u, "GET", "/", "localhost:8080", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Kaddio DICOM forwarder") {
		t.Fatalf("page not served: %d", rec.Code)
	}
	if rec := do(t, u, "GET", "/nope", "localhost:8080", "", nil); rec.Code != 404 {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
}

func TestOtherHostHeadersAreRefused(t *testing.T) {
	u, _ := newTestUI(t)
	for _, host := range []string{"evil.example:8080", "127.0.0.1:9999", "192.168.1.5:8080", "localhost"} {
		if rec := do(t, u, "GET", "/api/status", host, "", nil); rec.Code != http.StatusForbidden {
			t.Errorf("host %q should be refused, got %d", host, rec.Code)
		}
	}
}

func TestChangingThingsNeedsThePostMethodAndTheRequestHeader(t *testing.T) {
	u, reloads := newTestUI(t)
	valid := settingsRequest{URL: "https://x.example", AET: "A", Port: 11113, MaxParallel: 3, LogLevel: "debug", UIPort: 8080, MaxBackoff: 300}
	if rec := do(t, u, "GET", "/api/settings", "127.0.0.1:8080", "letmein", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET should be refused, got %d", rec.Code)
	}
	if rec := do(t, u, "POST", "/api/settings", "127.0.0.1:8080", "", valid); rec.Code != http.StatusForbidden {
		t.Errorf("a request without the header should be refused, got %d", rec.Code)
	}
	if len(readSavedSettings(u.stateDir)) != 0 || reloads.Load() != 0 {
		t.Fatal("nothing may change without the header")
	}
}

func TestSavingSettingsWritesTheFileKeepsTokenAndReloads(t *testing.T) {
	u, reloads := newTestUI(t)
	body := settingsRequest{URL: "https://x.example", AET: "NEWAET", Port: 11113, MaxParallel: 3, LogLevel: "debug", UIPort: 8081, MaxBackoff: 60, AllowedIPs: "192.168.1.0/24"}
	rec := do(t, u, "POST", "/api/settings", "127.0.0.1:8080", "letmein", body)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	saved := readSavedSettings(u.stateDir)
	if saved["KADDIO_TOKEN"] != "tok-secret-1" || saved["KADDIO_AET"] != "NEWAET" || saved["KADDIO_PORT"] != "11113" || saved["KADDIO_UI_PORT"] != "8081" || saved["KADDIO_ALLOWED_IPS"] != "192.168.1.0/24" {
		t.Fatalf("unexpected saved settings %v", saved)
	}
	info, _ := os.Stat(savedSettingsPath(u.stateDir))
	if info.Mode().Perm() != 0o600 {
		t.Errorf("settings file mode %o", info.Mode().Perm())
	}
	time.Sleep(500 * time.Millisecond)
	if reloads.Load() != 1 {
		t.Errorf("expected one reload, got %d", reloads.Load())
	}
}

func TestInvalidSettingsAreRejectedAndNotSaved(t *testing.T) {
	u, _ := newTestUI(t)
	ok := settingsRequest{URL: "https://x", AET: "A", Port: 11113, MaxParallel: 2, LogLevel: "info", UIPort: 8080, MaxBackoff: 300}
	with := func(change func(*settingsRequest)) settingsRequest {
		body := ok
		change(&body)
		return body
	}
	bad := []settingsRequest{
		with(func(b *settingsRequest) { b.URL = "ftp://x" }),
		with(func(b *settingsRequest) { b.AET = "" }),
		with(func(b *settingsRequest) { b.AET = "THIS-AE-TITLE-IS-FAR-TOO-LONG" }),
		with(func(b *settingsRequest) { b.Port = 0 }),
		with(func(b *settingsRequest) { b.Port = 70000 }),
		with(func(b *settingsRequest) { b.Port = 8080 }),
		with(func(b *settingsRequest) { b.MaxParallel = 0 }),
		with(func(b *settingsRequest) { b.LogLevel = "loud" }),
		with(func(b *settingsRequest) { b.AllowedIPs = "not-an-ip" }),
		with(func(b *settingsRequest) { b.MaxBackoff = 1 }),
		with(func(b *settingsRequest) { b.UIPort = 70000 }),
		with(func(b *settingsRequest) { b.UIPort = 70000 }),
		with(func(b *settingsRequest) { b.Spool = "/proc/definitely/not/writable" }),
	}
	for i, body := range bad {
		if rec := do(t, u, "POST", "/api/settings", "127.0.0.1:8080", "letmein", body); rec.Code != http.StatusBadRequest {
			t.Errorf("case %d: expected 400, got %d", i, rec.Code)
		}
	}
	if len(readSavedSettings(u.stateDir)) != 0 {
		t.Fatal("invalid settings must not be saved")
	}
}

func TestResetRemovesSavedSettings(t *testing.T) {
	u, _ := newTestUI(t)
	_ = writeSavedSettings(u.stateDir, map[string]string{"KADDIO_AET": "X"})
	if rec := do(t, u, "POST", "/api/settings/reset", "127.0.0.1:8080", "letmein", nil); rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	if len(readSavedSettings(u.stateDir)) != 0 {
		t.Fatal("saved settings should be gone")
	}
}

func TestRetryRejectedMovesFilesBackToTheQueue(t *testing.T) {
	u, _ := newTestUI(t)
	_ = os.WriteFile(u.spool.rejectedDir+"/a.dcm", []byte("x"), 0o644)
	_ = os.WriteFile(u.spool.rejectedDir+"/b.dcm", []byte("y"), 0o644)
	rec := do(t, u, "POST", "/api/retry-rejected", "127.0.0.1:8080", "letmein", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"requeued":2`) {
		t.Fatalf("unexpected answer %d %s", rec.Code, rec.Body.String())
	}
	if queued, _ := u.spool.queued(); len(queued) != 2 || len(u.spool.rejectedFiles()) != 0 {
		t.Fatalf("queue %v rejected %v", queued, u.spool.rejectedFiles())
	}
}

func TestSavedSettingsOverrideDefaults(t *testing.T) {
	saved := map[string]string{"KADDIO_AET": "SAVED", "KADDIO_PORT": "11200", "KADDIO_MAX_PARALLEL": "bad", "KADDIO_UI_PORT": "0"}
	got := applySavedSettings(defaultRunConfig(), saved)
	if got.aet != "SAVED" || got.port != 11200 {
		t.Errorf("saved values should win over defaults: %+v", got)
	}
	if got.parallel != 2 || got.uiPort != defaultUIPort || got.url != defaultURL {
		t.Errorf("unusable or missing saved values keep the default: %+v", got)
	}
}

func TestWebInterfaceMovesToTheNextFreePort(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	preferred := busy.Addr().(*net.TCPAddr).Port
	ln, port, err := listenForWebInterface(preferred, 11112)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if port == preferred {
		t.Fatalf("expected another port than %d", preferred)
	}
}

func TestUploaderStatsTrackSuccessAndErrors(t *testing.T) {
	u, _ := newTestUI(t)
	u.uploader.noteOutcome(outcomeRetry, http.ErrHandlerTimeout)
	if s := u.uploader.stats(); s.LastError == "" || s.Uploaded != 0 {
		t.Fatalf("%+v", s)
	}
	u.uploader.noteOutcome(outcomeDone, nil)
	if s := u.uploader.stats(); s.LastError != "" || s.Uploaded != 1 || s.LastSuccess.IsZero() {
		t.Fatalf("%+v", s)
	}
}

func TestAllowListsParseAddressesAndNetworks(t *testing.T) {
	nets, err := parseAllowedNets("192.168.1.0/24, 10.0.0.5 ; ::1")
	if err != nil || len(nets) != 3 {
		t.Fatalf("nets=%v err=%v", nets, err)
	}
	server := newSCP("KADDIO", nil, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	server.allowedNets = nets
	allowed := []string{"192.168.1.77", "10.0.0.5"}
	denied := []string{"192.168.2.1", "10.0.0.6", "8.8.8.8"}
	for _, ip := range allowed {
		if !server.ipAllowed(&net.TCPAddr{IP: net.ParseIP(ip)}) {
			t.Errorf("%s should be allowed", ip)
		}
	}
	for _, ip := range denied {
		if server.ipAllowed(&net.TCPAddr{IP: net.ParseIP(ip)}) {
			t.Errorf("%s should be refused", ip)
		}
	}
}

func TestEmptyAllowListsAllowEveryone(t *testing.T) {
	server := newSCP("KADDIO", nil, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if !server.ipAllowed(&net.TCPAddr{IP: net.ParseIP("8.8.8.8")}) {
		t.Fatal("no lists means no restriction")
	}
	if _, err := parseAllowedNets("300.1.1.1"); err == nil {
		t.Fatal("bad address must be an error")
	}
}

func TestSavedSettingsCanClearAValue(t *testing.T) {
	got := applySavedSettings(runConfig{allowedIPs: "10.0.0.0/8"}, map[string]string{"KADDIO_ALLOWED_IPS": ""})
	if got.allowedIPs != "" {
		t.Fatalf("%+v", got)
	}
}

func TestSetupModeStatusHasNoTokenPrefix(t *testing.T) {
	u, _ := newTestUI(t)
	u.cfg.token = ""
	u.setupNeeded = true
	status := u.status()
	if !status.SetupNeeded || status.TokenPrefix != "" {
		t.Fatalf("%+v", status)
	}
}

func TestLogsAndUpdateNeedTheRequestHeader(t *testing.T) {
	u, _ := newTestUI(t)
	for _, path := range []string{"/api/logs", "/api/update-check", "/api/update"} {
		if rec := do(t, u, "POST", path, "127.0.0.1:8080", "", nil); rec.Code != http.StatusForbidden {
			t.Errorf("%s: got %d", path, rec.Code)
		}
	}
}

func TestLogsReturnTheBufferedLines(t *testing.T) {
	u, _ := newTestUI(t)
	u.logs = &logBuffer{}
	_, _ = u.logs.Write([]byte("first\nsecond\n"))
	rec := do(t, u, "POST", "/api/logs", "127.0.0.1:8080", "letmein", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "first\\nsecond") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestRequestsFromOtherSitesAreRefused(t *testing.T) {
	u, _ := newTestUI(t)
	for origin, want := range map[string]int{"http://evil.example": http.StatusForbidden, "http://127.0.0.1:8080": 200} {
		req := httptest.NewRequest("POST", "http://127.0.0.1:8080/api/retry-rejected", bytes.NewReader(nil))
		req.Host = "127.0.0.1:8080"
		req.Header.Set(requestHeader, "1")
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		u.handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("origin %s: got %d, want %d", origin, rec.Code, want)
		}
	}
}

func TestSavedEditsIgnoreUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	_ = writeSavedSettings(dir, map[string]string{"KADDIO_UI_CODE": "old"})
	if _, saved := readSavedSettingsIfAny(dir); saved {
		t.Fatal("an unknown key is not a saved edit")
	}
}

func TestUploadAddressMustBeHTTPSExceptForLocalhost(t *testing.T) {
	good := runConfig{token: "t", aet: "A", port: 11112, parallel: 2, uiPort: 8080, maxBackoff: 300, logLevel: "info", spool: "/s"}
	for address, ok := range map[string]bool{
		"https://api.kaddio.com": true, "http://localhost:3200": true, "http://127.0.0.1:3200": true,
		"http://api.kaddio.com": false, "http://10.0.0.5": false, "ftp://x.example": false, "https://": false,
	} {
		cfg := good
		cfg.url = address
		if err := validateRunConfig(cfg); (err == nil) != ok {
			t.Errorf("%s: ok=%v err=%v", address, ok, err)
		}
	}
}

func TestForeignHostWarning(t *testing.T) {
	for address, want := range map[string]string{
		"https://api.kaddio.com": "", "https://kaddio.com": "", "http://localhost:3200": "",
		"https://example.org": "example.org", "https://kaddio.com.evil.example": "kaddio.com.evil.example",
	} {
		if got := urlWarning(address); got != want {
			t.Errorf("%s: got %q want %q", address, got, want)
		}
	}
}
