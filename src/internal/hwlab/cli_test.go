package hwlab

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cliPaths is a runner pointed at a fixture machine and a temp state dir.
func cliPaths(t *testing.T, m Machine) Paths {
	t.Helper()
	dir := t.TempDir()
	m.StateDir = dir
	p := DefaultPaths()
	p.StateDir = dir
	p.Probe = func() (Machine, error) { return m, nil }
	return p
}

func runCLI(t *testing.T, p Paths, args ...string) (int, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Main(args, &out, &errOut, p)
	return code, out.String() + errOut.String()
}

func TestCLIInventoryIsReadOnly(t *testing.T) {
	p := cliPaths(t, machine())
	code, out := runCLI(t, p, "inventory")
	if code != 0 {
		t.Fatalf("inventory exited %d:\n%s", code, out)
	}
	for _, want := range []string{"sda", "ZFL22EVQ", "sdb", "PNY061822391501054BE", "sdc", "1919E18013E5", "system", "installer"} {
		if !strings.Contains(out, want) {
			t.Errorf("inventory does not mention %q:\n%s", want, out)
		}
	}
	// Read-only: nothing was written to the state dir.
	entries, _ := os.ReadDir(p.StateDir)
	if len(entries) != 0 {
		t.Errorf("inventory wrote to the state dir: %v", entries)
	}
}

func TestCLIDryRunWritesNothing(t *testing.T) {
	m := machine()
	p := cliPaths(t, m)
	code, out := runCLI(t, p, "run", "--dry-run", "--op", string(OpWipe), "--commit", testCommit, "--iso", testISO)
	if code != 2 {
		t.Errorf("an unapproved wipe dry-run exited %d, want 2 (refused):\n%s", code, out)
	}
	if !strings.Contains(out, "REFUSED") || !strings.Contains(out, "approval") {
		t.Errorf("the dry-run does not show the refusal:\n%s", out)
	}
	entries, _ := os.ReadDir(p.StateDir)
	if len(entries) != 0 {
		t.Errorf("the dry-run wrote to the state dir: %v", entries)
	}
}

func TestCLIDryRunAllowedAfterApproval(t *testing.T) {
	p := cliPaths(t, machine())
	writeApproval(t, p.StateDir, "approve "+string(OpWipe)+" serial=ZFL22EVQ commit="+testCommit+" iso="+testISO+"\n")
	code, out := runCLI(t, p, "run", "--dry-run", "--op", string(OpWipe), "--commit", testCommit, "--iso", testISO)
	if code != 0 {
		t.Fatalf("the approved dry-run exited %d:\n%s", code, out)
	}
	if !strings.Contains(out, "Allowed") {
		t.Errorf("the approved dry-run is not shown as allowed:\n%s", out)
	}
	// The approval is still there: a dry-run consumes nothing.
	if _, err := os.Stat(ApprovalPath(p.StateDir)); err != nil {
		t.Errorf("the dry-run consumed the approval: %v", err)
	}
}

func TestCLIStatus(t *testing.T) {
	p := cliPaths(t, machine())
	code, out := runCLI(t, p, "status")
	if code != 0 {
		t.Fatalf("status exited %d:\n%s", code, out)
	}
	if !strings.Contains(out, "no runs recorded") {
		t.Errorf("status:\n%s", out)
	}
}

func TestCLIApproveNeedsConfirmation(t *testing.T) {
	p := cliPaths(t, machine())
	// No terminal confirmation arrives on stdin: nothing is recorded.
	code, out := runCLI(t, p, "approve", "--op", string(OpWipe), "--serial", TargetSerial, "--commit", testCommit, "--iso", testISO)
	if code != 2 {
		t.Errorf("approve without confirmation exited %d, want 2:\n%s", code, out)
	}
	if _, err := os.Stat(ApprovalPath(p.StateDir)); err == nil {
		t.Error("approve recorded an approval without confirmation")
	}
	// Missing fields: refused before anything.
	if code, _ := runCLI(t, p, "approve", "--op", string(OpWipe)); code != 2 {
		t.Errorf("approve without fields exited %d, want 2", code)
	}
}

func TestCLIUnknownCommand(t *testing.T) {
	p := cliPaths(t, machine())
	if code, _ := runCLI(t, p, "frobnicate"); code != 2 {
		t.Errorf("an unknown command exited %d, want 2", code)
	}
	if code, _ := runCLI(t, p); code != 2 {
		t.Errorf("no command exited %d, want 2", code)
	}
	if code, _ := runCLI(t, p, "run", "--bogus"); code != 2 {
		t.Errorf("an unknown flag exited %d, want 2", code)
	}
}

func TestCLIBootCheck(t *testing.T) {
	p := cliPaths(t, machine())
	// No runs: this boot is nobody's.
	code, out := runCLI(t, p, "boot-check")
	if code != 1 || !strings.Contains(out, "not any recorded run") {
		t.Errorf("boot-check exited %d:\n%s", code, out)
	}
	// A run recorded for this boot: found.
	r := NewRun("tower-amd", "install")
	if err := r.Save(p.StateDir); err != nil {
		t.Fatal(err)
	}
	code, out = runCLI(t, p, "boot-check")
	if code != 0 || !strings.Contains(out, r.ID) {
		t.Errorf("boot-check exited %d:\n%s", code, out)
	}
	// A run from another boot is not this one.
	r2 := NewRun("tower-amd", "install")
	r2.BootID = "another-boot"
	if err := r2.Save(p.StateDir); err != nil {
		t.Fatal(err)
	}
	code, _ = runCLI(t, p, "boot-check")
	if code != 0 {
		t.Errorf("boot-check ignored the run for this boot: %d", code)
	}
	_ = filepath.Join(p.StateDir, "runs")
}
