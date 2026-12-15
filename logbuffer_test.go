package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestLogBufferKeepsTheLastLines(t *testing.T) {
	buffer := &logBuffer{}
	for i := 0; i < maxLogLines+20; i++ {
		fmt.Fprintf(buffer, "line %d\n", i)
	}
	lines := strings.Split(buffer.text(), "\n")
	if len(lines) != maxLogLines || lines[0] != "line 20" || lines[len(lines)-1] != fmt.Sprintf("line %d", maxLogLines+19) {
		t.Fatalf("got %d lines, first %q last %q", len(lines), lines[0], lines[len(lines)-1])
	}
}

func TestLogBufferJoinsPartialWrites(t *testing.T) {
	buffer := &logBuffer{}
	fmt.Fprint(buffer, "hel")
	fmt.Fprint(buffer, "lo\nwor")
	if buffer.text() != "hello" {
		t.Fatalf("%q", buffer.text())
	}
}
