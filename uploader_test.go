package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeKaddio struct {
	*httptest.Server
	mu       sync.Mutex
	bodies   [][]byte
	auths    []string
	types    []string
	statuses []int
	calls    atomic.Int32
}

func newFakeKaddio(statuses ...int) *fakeKaddio {
	f := &fakeKaddio{statuses: statuses}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		call := int(f.calls.Add(1)) - 1
		f.bodies = append(f.bodies, body)
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		f.types = append(f.types, r.Header.Get("Content-Type"))
		status := 200
		if len(f.statuses) > 0 {
			status = f.statuses[min(call, len(f.statuses)-1)]
		}
		f.mu.Unlock()
		if r.URL.Path != "/imaging/upload" || r.Method != http.MethodPost {
			status = 404
		}
		w.WriteHeader(status)
	}))
	return f
}

func queueFile(t *testing.T, sp *spool, name, content string) string {
	t.Helper()
	path := filepath.Join(sp.queueDir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func testUploader(t *testing.T, url string, sp *spool) *uploader {
	u := newUploader(url, "secret-token-1234", sp, 2, quietLogger())
	u.baseBackoff = time.Millisecond
	u.maxBackoff = 5 * time.Millisecond
	u.authPause = time.Hour
	return u
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestUploadSuccessSendsContractAndDeletesFile(t *testing.T) {
	srv := newFakeKaddio(200)
	defer srv.Close()
	sp, _ := openSpool(t.TempDir())
	path := queueFile(t, sp, "a.dcm", "dicom-bytes")
	testUploader(t, srv.URL, sp).runOnce(context.Background())

	if exists(path) {
		t.Fatal("file must be removed after a 2xx")
	}
	if string(srv.bodies[0]) != "dicom-bytes" || srv.auths[0] != "Bearer secret-token-1234" || srv.types[0] != "application/dicom" {
		t.Fatalf("unexpected request: %q %q %q", srv.bodies[0], srv.auths[0], srv.types[0])
	}
}

func TestPartialSuccess202CountsAsUploaded(t *testing.T) {
	srv := newFakeKaddio(202)
	defer srv.Close()
	sp, _ := openSpool(t.TempDir())
	path := queueFile(t, sp, "a.dcm", "x")
	testUploader(t, srv.URL, sp).runOnce(context.Background())
	if exists(path) {
		t.Fatal("202 should delete the spool file")
	}
}

func TestUnauthorizedKeepsFileAndPausesUploads(t *testing.T) {
	srv := newFakeKaddio(401)
	defer srv.Close()
	sp, _ := openSpool(t.TempDir())
	first := queueFile(t, sp, "a.dcm", "1")
	second := queueFile(t, sp, "b.dcm", "2")
	u := testUploader(t, srv.URL, sp)
	u.parallel = 1
	u.runOnce(context.Background())
	u.runOnce(context.Background())

	if !exists(first) || !exists(second) {
		t.Fatal("files must stay in the spool when the token is rejected")
	}
	if srv.calls.Load() != 1 {
		t.Fatalf("uploads should pause after a 401, saw %d calls", srv.calls.Load())
	}
}

func TestBadRequestMovesFileToRejected(t *testing.T) {
	for _, status := range []int{400, 413} {
		srv := newFakeKaddio(status)
		sp, _ := openSpool(t.TempDir())
		path := queueFile(t, sp, "bad.dcm", "garbage")
		testUploader(t, srv.URL, sp).runOnce(context.Background())
		srv.Close()

		if exists(path) {
			t.Fatalf("status %d: file still queued", status)
		}
		if !exists(filepath.Join(sp.rejectedDir, "bad.dcm")) {
			t.Fatalf("status %d: file not moved to rejected/", status)
		}
	}
}

func TestServerErrorIsRetriedUntilSuccess(t *testing.T) {
	srv := newFakeKaddio(500, 503, 200)
	defer srv.Close()
	sp, _ := openSpool(t.TempDir())
	path := queueFile(t, sp, "a.dcm", "x")
	u := testUploader(t, srv.URL, sp)
	for i := 0; i < 20 && exists(path); i++ {
		u.runOnce(context.Background())
		time.Sleep(10 * time.Millisecond)
	}
	if exists(path) {
		t.Fatal("file never uploaded")
	}
	if srv.calls.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", srv.calls.Load())
	}
}

func TestBackoffDelaysRetry(t *testing.T) {
	srv := newFakeKaddio(500, 200)
	defer srv.Close()
	sp, _ := openSpool(t.TempDir())
	path := queueFile(t, sp, "a.dcm", "x")
	u := testUploader(t, srv.URL, sp)
	u.baseBackoff = time.Hour
	u.maxBackoff = time.Hour
	u.runOnce(context.Background())
	u.runOnce(context.Background())
	if srv.calls.Load() != 1 || !exists(path) {
		t.Fatalf("retry happened before the backoff elapsed (%d calls)", srv.calls.Load())
	}
}

func TestOfflineThenOnlineAcrossRestart(t *testing.T) {
	sp, _ := openSpool(t.TempDir())
	path := queueFile(t, sp, "a.dcm", "payload")

	offline := httptest.NewServer(http.NotFoundHandler())
	url := offline.URL
	offline.Close()
	testUploader(t, url, sp).runOnce(context.Background())
	if !exists(path) {
		t.Fatal("file lost while Kaddio was unreachable")
	}

	srv := newFakeKaddio(200)
	defer srv.Close()
	restarted := testUploader(t, srv.URL, sp)
	restarted.runOnce(context.Background())
	if exists(path) || string(srv.bodies[0]) != "payload" {
		t.Fatal("queued file was not uploaded after the restart")
	}
}

func TestUploadsInOrderWithBoundedParallelism(t *testing.T) {
	var running, peak atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := running.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		running.Add(-1)
	}))
	defer srv.Close()
	sp, _ := openSpool(t.TempDir())
	for _, name := range []string{"1.dcm", "2.dcm", "3.dcm", "4.dcm", "5.dcm"} {
		queueFile(t, sp, name, name)
	}
	u := testUploader(t, srv.URL, sp)
	u.parallel = 2
	u.runOnce(context.Background())
	if peak.Load() > 2 {
		t.Fatalf("parallelism exceeded the limit: %d", peak.Load())
	}
	if files, _ := sp.queued(); len(files) != 0 {
		t.Fatalf("files left: %v", files)
	}
}

func TestCancelledContextKeepsFile(t *testing.T) {
	srv := newFakeKaddio(200)
	defer srv.Close()
	sp, _ := openSpool(t.TempDir())
	path := queueFile(t, sp, "a.dcm", "x")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	testUploader(t, srv.URL, sp).runOnce(ctx)
	if !exists(path) {
		t.Fatal("cancelled upload must keep the file")
	}
}

func TestEndToEndStoreThenUpload(t *testing.T) {
	srv := newFakeKaddio(200)
	defer srv.Close()
	_, sp, addr := startSCP(t)
	c := dialSCU(t, addr)
	c.associate("KADDIO", []pcRequest{{1, uidUSStorage, []string{uidExplicitLE}}})
	dataset := implicitDataset(uidUSStorage, "7.7.7", 30000)
	if status := c.store(1, uidUSStorage, "7.7.7", dataset); status != statusSuccess {
		t.Fatalf("status %#x", status)
	}
	testUploader(t, srv.URL, sp).runOnce(context.Background())
	if len(srv.bodies) != 1 {
		t.Fatalf("expected one upload, got %d", len(srv.bodies))
	}
	body := srv.bodies[0]
	if string(body[128:132]) != "DICM" || len(body) < len(dataset) {
		t.Fatal("uploaded body is not a Part 10 file")
	}
	if files, _ := sp.queued(); len(files) != 0 {
		t.Fatal("spool should be empty after upload")
	}
}

func TestStoreSucceedsWhileKaddioIsOffline(t *testing.T) {
	_, sp, addr := startSCP(t)
	c := dialSCU(t, addr)
	c.associate("KADDIO", []pcRequest{{1, uidCTStorage, allSyntaxes()}})
	if status := c.store(1, uidCTStorage, "8.8.8", implicitDataset(uidCTStorage, "8.8.8", 10)); status != statusSuccess {
		t.Fatalf("modality must get success without Kaddio, got %#x", status)
	}
	if files, _ := sp.queued(); len(files) != 1 {
		t.Fatal("instance must wait in the spool")
	}
}
