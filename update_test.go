package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIsNewerVersion(t *testing.T) {
	cases := []struct {
		candidate, current string
		want               bool
	}{
		{"v0.3.5", "v0.3.4", true},
		{"v0.3.4", "v0.3.4", false},
		{"v0.3.3", "v0.3.4", false},
		{"v0.10.0", "v0.9.9", true},
		{"v1.0.0", "0.9.9", true},
	}
	for _, c := range cases {
		if got := isNewerVersion(c.candidate, c.current); got != c.want {
			t.Errorf("isNewerVersion(%q, %q) = %v, want %v", c.candidate, c.current, got, c.want)
		}
	}
}

func TestChecksumFor(t *testing.T) {
	sums := "aaa  kaddio-dicom-forwarder-linux-amd64\nbbb *kaddio-dicom-forwarder-windows-amd64.exe\n"
	if got := checksumFor(sums, "kaddio-dicom-forwarder-linux-amd64"); got != "aaa" {
		t.Errorf("got %q", got)
	}
	if got := checksumFor(sums, "kaddio-dicom-forwarder-windows-amd64.exe"); got != "bbb" {
		t.Errorf("got %q", got)
	}
	if got := checksumFor(sums, "missing"); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestLatestVersionReadsRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/tag/v9.9.9", http.StatusFound)
	}))
	defer server.Close()
	previous := updateBaseURL
	updateBaseURL = server.URL + "/releases"
	defer func() { updateBaseURL = previous }()
	got, err := latestVersion(server.Client())
	if err != nil || got != "v9.9.9" {
		t.Fatalf("latestVersion = %q, %v", got, err)
	}
}

func TestDownloadVerifiedRejectsWrongChecksum(t *testing.T) {
	asset := releaseAssetName()
	mux := http.NewServeMux()
	mux.HandleFunc("/download/v1.0.0/SHA256SUMS", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("0000  " + asset + "\n"))
	})
	mux.HandleFunc("/download/v1.0.0/"+asset, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("binary")) })
	server := httptest.NewServer(mux)
	defer server.Close()
	previous := updateBaseURL
	updateBaseURL = server.URL
	defer func() { updateBaseURL = previous }()
	dir := t.TempDir()
	if _, err := downloadVerified(server.Client(), "v1.0.0", dir); err == nil {
		t.Fatal("expected a checksum error")
	}
}
