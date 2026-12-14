package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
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
	cfg := runConfig{token: "tok-secret-1", url: "https://api.kaddio.com", aet: "KADDIO", logLevel: "info", port: 11112, parallel: 2}
	return &ui{
		cfg: cfg, spoolDir: dir, spool: sp, uploader: newUploader(cfg.url, cfg.token, sp, 2, log),
		port: 8080, code: "letmein", startedAt: time.Now(), log: log,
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
		req.Header.Set(accessCodeHeader, code)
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

func TestChangingThingsNeedsThePostMethodAndTheAccessCode(t *testing.T) {
	u, reloads := newTestUI(t)
	valid := settingsRequest{URL: "https://x.example", AET: "A", Port: 11113, MaxParallel: 3, LogLevel: "debug"}
	if rec := do(t, u, "GET", "/api/settings", "127.0.0.1:8080", "letmein", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET should be refused, got %d", rec.Code)
	}
	for _, code := range []string{"", "wrong", "letmein "} {
		if rec := do(t, u, "POST", "/api/settings", "127.0.0.1:8080", code, valid); rec.Code != http.StatusUnauthorized {
			t.Errorf("code %q should be refused, got %d", code, rec.Code)
		}
	}
	if len(readSavedSettings(u.spoolDir)) != 0 || reloads.Load() != 0 {
		t.Fatal("nothing may change without the code")
	}
}

func TestNoAccessCodeMeansNothingCanBeChanged(t *testing.T) {
	u, _ := newTestUI(t)
	u.code = ""
	if rec := do(t, u, "POST", "/api/settings", "127.0.0.1:8080", "", settingsRequest{}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("got %d", rec.Code)
	}
}

func TestSavingSettingsWritesTheFileKeepsTokenAndReloads(t *testing.T) {
	u, reloads := newTestUI(t)
	body := settingsRequest{URL: "https://x.example", AET: "NEWAET", Port: 11113, MaxParallel: 3, LogLevel: "debug"}
	rec := do(t, u, "POST", "/api/settings", "127.0.0.1:8080", "letmein", body)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	saved := readSavedSettings(u.spoolDir)
	if saved["KADDIO_TOKEN"] != "tok-secret-1" || saved["KADDIO_AET"] != "NEWAET" || saved["KADDIO_PORT"] != "11113" {
		t.Fatalf("unexpected saved settings %v", saved)
	}
	info, _ := os.Stat(savedSettingsPath(u.spoolDir))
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
	bad := []settingsRequest{
		{URL: "ftp://x", AET: "A", Port: 11113, MaxParallel: 2, LogLevel: "info"},
		{URL: "https://x", AET: "", Port: 11113, MaxParallel: 2, LogLevel: "info"},
		{URL: "https://x", AET: "THIS-AE-TITLE-IS-FAR-TOO-LONG", Port: 11113, MaxParallel: 2, LogLevel: "info"},
		{URL: "https://x", AET: "A", Port: 0, MaxParallel: 2, LogLevel: "info"},
		{URL: "https://x", AET: "A", Port: 70000, MaxParallel: 2, LogLevel: "info"},
		{URL: "https://x", AET: "A", Port: 8080, MaxParallel: 2, LogLevel: "info"},
		{URL: "https://x", AET: "A", Port: 11113, MaxParallel: 0, LogLevel: "info"},
		{URL: "https://x", AET: "A", Port: 11113, MaxParallel: 2, LogLevel: "loud"},
	}
	for i, body := range bad {
		if rec := do(t, u, "POST", "/api/settings", "127.0.0.1:8080", "letmein", body); rec.Code != http.StatusBadRequest {
			t.Errorf("case %d: expected 400, got %d", i, rec.Code)
		}
	}
	if len(readSavedSettings(u.spoolDir)) != 0 {
		t.Fatal("invalid settings must not be saved")
	}
}

func TestResetRemovesSavedSettings(t *testing.T) {
	u, _ := newTestUI(t)
	_ = writeSavedSettings(u.spoolDir, map[string]string{"KADDIO_AET": "X"})
	if rec := do(t, u, "POST", "/api/settings/reset", "127.0.0.1:8080", "letmein", nil); rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	if len(readSavedSettings(u.spoolDir)) != 0 {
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

func TestSavedSettingsOverrideEnvironmentButNotCommandLineFlags(t *testing.T) {
	base := runConfig{token: "env-token", url: "https://env", aet: "ENV", logLevel: "info", port: 11112, parallel: 2}
	saved := map[string]string{"KADDIO_AET": "SAVED", "KADDIO_PORT": "11200", "KADDIO_URL": "https://saved", "KADDIO_MAX_PARALLEL": "bad"}
	got := applySavedSettings(base, map[string]bool{"url": true}, saved)
	if got.aet != "SAVED" || got.port != 11200 {
		t.Errorf("saved values should win over environment: %+v", got)
	}
	if got.url != "https://env" {
		t.Errorf("an explicit flag must win over saved settings: %+v", got)
	}
	if got.parallel != 2 || got.token != "env-token" {
		t.Errorf("unparsable or missing saved values keep the base: %+v", got)
	}
}

func TestAccessCodesAreRandomAndSimple(t *testing.T) {
	a, b := randomAccessCode(), randomAccessCode()
	if len(a) != 8 || a == b {
		t.Fatalf("codes %q %q", a, b)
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
