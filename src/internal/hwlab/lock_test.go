package hwlab

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLockIsExclusive(t *testing.T) {
	dir := t.TempDir()
	first, err := AcquireLock(dir, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()

	// A second run, in this process or another, cannot take it.
	second, err := AcquireLock(dir, "run-2")
	if err == nil {
		second.Release()
		t.Fatal("a second run took the lock while the first held it")
	}
	if !strings.Contains(err.Error(), "run-1") {
		t.Errorf("the refusal does not name the holder: %v", err)
	}

	// After release, the next run may take it, and the holder record follows.
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	third, err := AcquireLock(dir, "run-3")
	if err != nil {
		t.Fatalf("the lock stayed taken after release: %v", err)
	}
	defer third.Release()
	data, err := os.ReadFile(filepath.Join(dir, "lock.holder"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "run-3") {
		t.Errorf("holder record = %q, want run-3", data)
	}
}

func TestLockFileIsDurable(t *testing.T) {
	dir := t.TempDir()
	l, err := AcquireLock(dir, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	// Durable: the holder record is on disk while the run is live, so a
	// crashed run leaves evidence, and a reboot keeps the file.
	if _, err := os.Stat(filepath.Join(dir, "lock.holder")); err != nil {
		t.Errorf("no holder record on disk: %v", err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	// Released, not deleted: the file survives, the lock does not.
	if _, err := os.Stat(filepath.Join(dir, "lock")); err != nil {
		t.Errorf("the lock file was removed: %v", err)
	}
	next, err := AcquireLock(dir, "run-2")
	if err != nil {
		t.Fatalf("the released lock is still taken: %v", err)
	}
	next.Release()
}
