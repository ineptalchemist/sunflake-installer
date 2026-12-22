package hwlab

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Lock is the one-hardware-run-at-a-time lock. It is an flock(2) on a real
// file in the state directory: the kernel releases it when the process dies,
// so a crashed run does not leave the lab locked forever, while the file and
// its holder record survive a reboot for the record.
type Lock struct {
	file *os.File
	path string
}

// LockPath is the lock file.
func LockPath(stateDir string) string { return filepath.Join(stateDir, "lock") }

// HolderPath is the human-readable record of the current holder.
func HolderPath(stateDir string) string { return filepath.Join(stateDir, "lock.holder") }

// AcquireLock takes the lock for runID, or refuses naming the holder. It
// never waits: a second hardware run is a mistake, not a queue.
func AcquireLock(stateDir, runID string) (*Lock, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}
	path := LockPath(stateDir)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		holder, _ := os.ReadFile(HolderPath(stateDir))
		f.Close()
		return nil, fmt.Errorf("another hardware run holds %s (%s)", path, oneLine(string(holder), "holder unknown"))
	}
	// The holder record is written after the lock is taken, so it always
	// describes the process that holds it.
	record := fmt.Sprintf("run %s\npid %d\nsince %s\n", runID, os.Getpid(), time.Now().Format(time.RFC3339))
	if err := os.WriteFile(HolderPath(stateDir), []byte(record), 0o600); err != nil {
		f.Close()
		return nil, err
	}
	return &Lock{file: f, path: path}, nil
}

// Release gives the lock up. The file stays: the lock is the flock, not the
// file's existence, and keeping it noauto-simple across reboots.
func (l *Lock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	err := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	if cerr := l.file.Close(); err == nil {
		err = cerr
	}
	l.file = nil
	return err
}

// oneLine shortens a multi-line record for an error message.
func oneLine(s, fallback string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			s = s[:i]
			break
		}
	}
	if s == "" {
		return fallback
	}
	return s
}
