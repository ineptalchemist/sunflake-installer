package tui

import (
	"strings"
	"testing"
)

func TestConsoleKeepsLines(t *testing.T) {
	c := newConsole()
	if !c.empty() {
		t.Error("a new console is not empty")
	}
	// Children write in chunks: a line may arrive in pieces.
	c.Write([]byte("$ disko --mode "))
	c.Write([]byte("destroy,format,mount\n"))
	c.Write([]byte("no newline yet"))
	if got := c.tail(10); len(got) != 2 || got[0] != "$ disko --mode destroy,format,mount" || got[1] != "no newline yet" {
		t.Errorf("tail = %q", got)
	}
	if c.empty() {
		t.Error("a written console is empty")
	}
	c.Write([]byte("\n"))
	if got := c.tail(10); len(got) != 2 || got[1] != "no newline yet" {
		t.Errorf("the open line was not closed: %q", got)
	}
}

func TestConsoleCarriageReturnRewrites(t *testing.T) {
	c := newConsole()
	// Progress output rewrites its line: the screen keeps the final state,
	// not one ever-growing line.
	c.Write([]byte("10%\r50%\r100%\ndone\n"))
	want := []string{"10%", "50%", "100%", "done"}
	if got := c.tail(10); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("tail = %q, want %q", got, want)
	}
}

func TestConsoleDropsEscapes(t *testing.T) {
	c := newConsole()
	c.Write([]byte("\x1b[1;32mgreen\x1b[0m plain \x1b[2K\x1bc\x1b[?25lcleared\n"))
	if got := c.tail(1)[0]; got != "green plain cleared" {
		t.Errorf("line = %q", got)
	}
	// A sequence split across writes is still dropped whole.
	c.Write([]byte("a\x1b["))
	c.Write([]byte("31mb\n"))
	if got := c.tail(1)[0]; got != "ab" {
		t.Errorf("split sequence: line = %q", got)
	}
}

func TestConsoleTailIsBounded(t *testing.T) {
	c := newConsole()
	for i := 0; i < maxConsoleLines+50; i++ {
		c.Write([]byte("line\n"))
	}
	if n := len(c.tail(0)); n != maxConsoleLines {
		t.Errorf("kept %d lines, want %d", n, maxConsoleLines)
	}
	if got := c.tail(3); len(got) != 3 || strings.Join(got, "") != "linelineline" {
		t.Errorf("tail(3) = %q", got)
	}
}
