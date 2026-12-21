package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// Logger is the install log: everything written to it goes to the terminal
// and to the log file, so the screen can be scrolled back later.
type Logger struct {
	mu   sync.Mutex
	file *os.File
	term io.Writer
}

// NewLogger opens (or appends to) the log file at path and mirrors to term.
// A nil term discards the terminal side; the file is always written.
func NewLogger(path string, term io.Writer) (*Logger, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	_ = f.Chmod(0o600)
	if term == nil {
		term = io.Discard
	}
	return &Logger{file: f, term: term}, nil
}

// Close closes the log file.
func (l *Logger) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	return l.file.Close()
}

// QuietRunner runs commands without writing anywhere. The TUI uses it for
// its probes, which must not disturb the screen.
func QuietRunner() Runner { return execRunner{log: &Logger{term: io.Discard}} }

// Write implements io.Writer; a child process's stdout and stderr arrive here.
func (l *Logger) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, err := l.term.Write(p)
	if l.file != nil {
		if _, ferr := l.file.Write(p); ferr != nil && err == nil {
			err = ferr
		}
	}
	return n, err
}

// Printf writes a line to the terminal and the log.
func (l *Logger) Printf(format string, args ...any) {
	if !strings.HasSuffix(format, "\n") {
		format += "\n"
	}
	fmt.Fprintf(l, format, args...)
}

// Command echoes a command line before it runs. argv never holds a secret:
// secrets travel on stdin.
func (l *Logger) Command(argv []string) {
	l.Printf("$ %s", strings.Join(argv, " "))
}

// Runner runs a child process with the given argv, never a shell. stdin is
// piped to it when non-nil. stdout receives the process's output when
// non-nil; otherwise the output goes to the log and the terminal together
// with stderr. Implementations must not put stdin in argv or the environment.
type Runner interface {
	Run(ctx context.Context, argv []string, stdin io.Reader, stdout io.Writer) error
	Output(ctx context.Context, argv ...string) ([]byte, error)
}

// newExecRunner is the Runner that really runs things, echoing to log.
func newExecRunner(log *Logger) Runner { return execRunner{log: log} }

// execRunner runs a child and logs it.
type execRunner struct{ log *Logger }

var _ Runner = execRunner{}

func (r execRunner) Run(ctx context.Context, argv []string, stdin io.Reader, stdout io.Writer) error {
	r.log.Command(argv)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = stdin
	if stdout == nil {
		stdout = r.log
	}
	cmd.Stdout = stdout
	cmd.Stderr = r.log
	return cmd.Run()
}

func (r execRunner) Output(ctx context.Context, argv ...string) ([]byte, error) {
	var buf strings.Builder
	if err := r.Run(ctx, argv, nil, &buf); err != nil {
		return nil, err
	}
	return []byte(buf.String()), nil
}
