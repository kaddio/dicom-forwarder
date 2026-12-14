package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type uploadOutcome int

const (
	outcomeDone uploadOutcome = iota
	outcomeRejected
	outcomeRetry
	outcomeAuthFailed
)

type fileState struct {
	attempts int
	next     time.Time
}

type uploader struct {
	endpoint    string
	token       string
	client      *http.Client
	spool       *spool
	log         *slog.Logger
	parallel    int
	baseBackoff time.Duration
	maxBackoff  time.Duration
	authPause   time.Duration
	userAgent   string
	now         func() time.Time

	mu          sync.Mutex
	states      map[string]*fileState
	pausedUntil time.Time
	uploaded    int64
	rejected    int64
	lastSuccess time.Time
	lastError   string
	lastErrorAt time.Time
}

func newUploader(baseURL, token string, sp *spool, parallel int, log *slog.Logger) *uploader {
	if parallel < 1 {
		parallel = 1
	}
	return &uploader{
		endpoint:    strings.TrimRight(baseURL, "/") + "/imaging/upload",
		token:       token,
		client:      &http.Client{Timeout: 10 * time.Minute},
		spool:       sp,
		log:         log,
		parallel:    parallel,
		baseBackoff: 2 * time.Second,
		maxBackoff:  5 * time.Minute,
		authPause:   time.Minute,
		userAgent:   "kaddio-dicom-forwarder/" + version,
		now:         time.Now,
		states:      map[string]*fileState{},
	}
}

func (u *uploader) post(ctx context.Context, body io.Reader, size int64) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.endpoint, body)
	if err != nil {
		return 0, err
	}
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+u.token)
	req.Header.Set("Content-Type", "application/dicom")
	req.Header.Set("User-Agent", u.userAgent)
	resp, err := u.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, nil
}

func (u *uploader) uploadOne(ctx context.Context, path string) (uploadOutcome, error) {
	f, err := os.Open(path)
	if err != nil {
		return outcomeRetry, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return outcomeRetry, err
	}
	status, err := u.post(ctx, f, info.Size())
	if err != nil {
		return outcomeRetry, err
	}
	switch {
	case status >= 200 && status < 300:
		return outcomeDone, nil
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return outcomeAuthFailed, fmt.Errorf("server answered %d: token not accepted", status)
	case status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge ||
		status == http.StatusUnsupportedMediaType || status == http.StatusUnprocessableEntity:
		return outcomeRejected, fmt.Errorf("server rejected the file with status %d", status)
	default:
		return outcomeRetry, fmt.Errorf("server answered %d", status)
	}
}

func (u *uploader) backoff(attempts int) time.Duration {
	d := u.baseBackoff
	for i := 1; i < attempts && d < u.maxBackoff; i++ {
		d *= 2
	}
	if d > u.maxBackoff {
		d = u.maxBackoff
	}
	if d > 0 {
		d += time.Duration(rand.Int63n(int64(d)/4 + 1))
	}
	return d
}

func (u *uploader) due(path string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	st, ok := u.states[path]
	return !ok || !u.now().Before(st.next)
}

func (u *uploader) record(path string, outcome uploadOutcome) {
	u.mu.Lock()
	defer u.mu.Unlock()
	switch outcome {
	case outcomeDone, outcomeRejected:
		delete(u.states, path)
	case outcomeAuthFailed:
		u.pausedUntil = u.now().Add(u.authPause)
	case outcomeRetry:
		st := u.states[path]
		if st == nil {
			st = &fileState{}
			u.states[path] = st
		}
		st.attempts++
		st.next = u.now().Add(u.backoff(st.attempts))
	}
}

type uploadStats struct {
	Uploaded    int64
	Rejected    int64
	LastSuccess time.Time
	LastError   string
	LastErrorAt time.Time
	Paused      bool
}

func (u *uploader) stats() uploadStats {
	u.mu.Lock()
	defer u.mu.Unlock()
	return uploadStats{
		Uploaded: u.uploaded, Rejected: u.rejected,
		LastSuccess: u.lastSuccess, LastError: u.lastError, LastErrorAt: u.lastErrorAt,
		Paused: u.now().Before(u.pausedUntil),
	}
}

func (u *uploader) noteOutcome(outcome uploadOutcome, err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	switch outcome {
	case outcomeDone:
		u.uploaded++
		u.lastSuccess = u.now()
		u.lastError = ""
	case outcomeRejected:
		u.rejected++
	}
	if err != nil {
		u.lastError = err.Error()
		u.lastErrorAt = u.now()
	}
}

func (u *uploader) paused() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.now().Before(u.pausedUntil)
}

// runOnce uploads every queued file that is due, at most u.parallel at a time,
// and returns when all of them have been attempted.
func (u *uploader) runOnce(ctx context.Context) {
	if u.paused() {
		return
	}
	paths, err := u.spool.queued()
	if err != nil {
		u.log.Error("cannot list spool", "err", err)
		return
	}
	sem := make(chan struct{}, u.parallel)
	var wg sync.WaitGroup
	for _, path := range paths {
		if ctx.Err() != nil || u.paused() {
			break
		}
		if !u.due(path) {
			continue
		}
		sem <- struct{}{}
		if ctx.Err() != nil || u.paused() {
			<-sem
			break
		}
		wg.Add(1)
		go func(path string) {
			defer wg.Done()
			defer func() { <-sem }()
			u.handle(ctx, path)
		}(path)
	}
	wg.Wait()
}

func (u *uploader) handle(ctx context.Context, path string) {
	outcome, err := u.uploadOne(ctx, path)
	if ctx.Err() != nil {
		return
	}
	switch outcome {
	case outcomeDone:
		if rmErr := os.Remove(path); rmErr != nil {
			u.log.Error("uploaded but could not remove spool file", "file", path, "err", rmErr)
		}
		u.log.Info("uploaded", "file", path)
	case outcomeRejected:
		if mvErr := u.spool.reject(path); mvErr != nil {
			u.log.Error("cannot move rejected file", "file", path, "err", mvErr)
		}
		u.log.Error("file rejected by Kaddio, moved to rejected/", "file", path, "err", err)
	case outcomeAuthFailed:
		u.log.Error("upload paused, check the token", "err", err, "pauseFor", u.authPause.String())
	case outcomeRetry:
		u.log.Warn("upload failed, will retry", "file", path, "err", err)
	}
	u.noteOutcome(outcome, err)
	u.record(path, outcome)
}

func (u *uploader) run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		u.runOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-u.spool.wake:
		}
	}
}
