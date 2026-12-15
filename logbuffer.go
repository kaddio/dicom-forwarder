package main

import (
	"strings"
	"sync"
)

const maxLogLines = 500

type logBuffer struct {
	mu      sync.Mutex
	lines   []string
	partial string
}

func (b *logBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	pieces := strings.Split(b.partial+string(data), "\n")
	b.partial = pieces[len(pieces)-1]
	b.lines = append(b.lines, pieces[:len(pieces)-1]...)
	if extra := len(b.lines) - maxLogLines; extra > 0 {
		b.lines = append([]string(nil), b.lines[extra:]...)
	}
	return len(data), nil
}

func (b *logBuffer) text() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.lines, "\n")
}
