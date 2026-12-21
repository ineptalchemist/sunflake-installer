package tui

import (
	"strings"
	"sync"
)

// maxConsoleLines is how much of the engine's output the running screen keeps.
// The install log has all of it; this is only what fits on the screen.
const maxConsoleLines = 400

// console is where the engine's output goes while the TUI runs it: a bounded
// tail of its lines, safe for the engine's goroutine to write while the UI
// reads it.
type console struct {
	mu      sync.Mutex
	lines   []string
	partial string // the last line, still open: children write in chunks
	escape  byte   // 0, 'ESC' inside an escape sequence, or 'CSI' inside one
}

func newConsole() *console { return &console{} }

// Write implements io.Writer. A carriage return ends a line like a newline
// does: progress output rewrites its line with \r, and the screen keeps the
// final state of each rewrite rather than one ever-growing line. Colour
// sequences are dropped: the screen has its own palette, and the raw bytes
// would only garble it.
func (c *console) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range string(p) {
		switch c.escape {
		case 0:
		case 1: // after ESC
			if r == '[' {
				c.escape = 2
				continue
			}
			// A two-character sequence (ESC c, ESC 7, ...): its second byte
			// is consumed with it, and the next byte is ordinary again.
			c.escape = 0
			continue
		case 2: // inside CSI: parameter bytes, then a final byte 0x40-0x7E
			if r >= 0x40 && r <= 0x7e {
				c.escape = 0
			}
			continue
		}
		switch {
		case r == 0x1b:
			c.escape = 1
		case r == '\n' || r == '\r':
			c.lines = append(c.lines, c.partial)
			c.partial = ""
		case r == '\t':
			c.partial += "  "
		case r < 0x20:
			// Other control characters (backspace, bell) have no meaning
			// on a redrawn screen.
		default:
			c.partial += string(r)
		}
	}
	if len(c.lines) > maxConsoleLines {
		c.lines = append([]string(nil), c.lines[len(c.lines)-maxConsoleLines:]...)
	}
	return len(p), nil
}

// tail returns the last n lines, with the open line last. n <= 0 returns
// everything kept.
func (c *console) tail(n int) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	lines := c.lines
	if c.partial != "" {
		lines = append(append([]string(nil), lines...), c.partial)
	}
	if n > 0 && len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return append([]string(nil), lines...)
}

// empty reports whether nothing has been written yet.
func (c *console) empty() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.lines) == 0 && c.partial == ""
}

// String is the whole tail, for tests and the result screen.
func (c *console) String() string { return strings.Join(c.tail(0), "\n") }
