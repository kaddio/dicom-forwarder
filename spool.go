package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

type spool struct {
	tmpDir      string
	queueDir    string
	rejectedDir string
	seq         atomic.Uint64
	wake        chan struct{}
	received    atomic.Int64
	lastStored  atomic.Int64
}

func openSpool(root string) (*spool, error) {
	s := &spool{
		tmpDir:      filepath.Join(root, "tmp"),
		queueDir:    filepath.Join(root, "queue"),
		rejectedDir: filepath.Join(root, "rejected"),
		wake:        make(chan struct{}, 1),
	}
	for _, dir := range []string{s.tmpDir, s.queueDir, s.rejectedDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	leftovers, _ := filepath.Glob(filepath.Join(s.tmpDir, "*"))
	for _, path := range leftovers {
		_ = os.Remove(path)
	}
	return s, nil
}

func sanitizeUID(uid string) string {
	var b strings.Builder
	for _, r := range uid {
		if (r >= '0' && r <= '9') || r == '.' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[len(out)-64:]
	}
	if out == "" {
		out = "unknown"
	}
	return out
}

type storeWriter struct {
	spool *spool
	file  *os.File
	tmp   string
	name  string
	bytes int64
}

func (s *spool) newStore(sopClass, sopInstance, transferSyntax string) (*storeWriter, error) {
	name := fmt.Sprintf("%020d-%06d-%s.dcm", time.Now().UnixNano(), s.seq.Add(1), sanitizeUID(sopInstance))
	tmp := filepath.Join(s.tmpDir, name)
	f, err := os.Create(tmp)
	if err != nil {
		return nil, err
	}
	w := &storeWriter{spool: s, file: f, tmp: tmp, name: name}
	if _, err := w.Write(buildFileMeta(sopClass, sopInstance, transferSyntax)); err != nil {
		w.Abort()
		return nil, err
	}
	return w, nil
}

func (w *storeWriter) Write(p []byte) (int, error) {
	n, err := w.file.Write(p)
	w.bytes += int64(n)
	return n, err
}

func (w *storeWriter) Commit() (string, error) {
	if err := w.file.Sync(); err != nil {
		w.Abort()
		return "", err
	}
	if err := w.file.Close(); err != nil {
		_ = os.Remove(w.tmp)
		return "", err
	}
	final := filepath.Join(w.spool.queueDir, w.name)
	if err := os.Rename(w.tmp, final); err != nil {
		_ = os.Remove(w.tmp)
		return "", err
	}
	w.spool.received.Add(1)
	w.spool.lastStored.Store(time.Now().UnixNano())
	select {
	case w.spool.wake <- struct{}{}:
	default:
	}
	return final, nil
}

func (w *storeWriter) Abort() {
	_ = w.file.Close()
	_ = os.Remove(w.tmp)
}

func (s *spool) queued() ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(s.queueDir, "*.dcm"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	return paths, nil
}

func (s *spool) reject(path string) error {
	return os.Rename(path, filepath.Join(s.rejectedDir, filepath.Base(path)))
}

func (s *spool) rejectedFiles() []string {
	paths, _ := filepath.Glob(filepath.Join(s.rejectedDir, "*.dcm"))
	return paths
}

func (s *spool) requeueRejected() (int, error) {
	moved := 0
	for _, path := range s.rejectedFiles() {
		if err := os.Rename(path, filepath.Join(s.queueDir, filepath.Base(path))); err != nil {
			return moved, err
		}
		moved++
	}
	if moved > 0 {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	return moved, nil
}
