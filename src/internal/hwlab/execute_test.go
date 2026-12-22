package hwlab

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

// fakeExec records the commands instead of running them and can refuse a
// device check.
type fakeExec struct {
	cmds      [][]string
	verified  []string
	fail      map[string]error
	failCheck error
}

func (f *fakeExec) Run(argv ...string) error {
	f.cmds = append(f.cmds, argv)
	if err, ok := f.fail[argv[0]]; ok {
		return err
	}
	return nil
}

func (f *fakeExec) VerifyDevice(path, want string) error {
	f.verified = append(f.verified, path+"="+want)
	return f.failCheck
}

func TestExecutorRunsOnlyThePlannedTarget(t *testing.T) {
	dir := t.TempDir()
	writeApproval(t, dir, "approve "+string(OpWipe)+" serial=ZFL22EVQ commit="+testCommit+" iso="+testISO+"\n")
	m := machine()
	m.StateDir = dir
	ex := &fakeExec{}
	var out bytes.Buffer
	p := Plan(m, Request{Op: string(OpWipe), Commit: testCommit, ISO: testISO})
	if !p.Allowed {
		t.Fatalf("refused: %v", p.Refusals)
	}
	if code := executeWith(&out, &out, dir, p, ex); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if len(ex.cmds) == 0 {
		t.Fatal("the executor ran nothing")
	}
	// The device is checked by serial before anything is run on it.
	if len(ex.verified) == 0 || !strings.Contains(ex.verified[0], TargetSerial) {
		t.Errorf("verified = %v", ex.verified)
	}
	for _, argv := range ex.cmds {
		joined := strings.Join(argv, " ")
		// Every command names the target by its serial link, never sdc,
		// never a bare /dev/sda.
		if !strings.Contains(joined, TargetSerial) {
			t.Errorf("a command does not name the target by serial: %q", joined)
		}
		if strings.Contains(joined, SystemSerial) || strings.Contains(joined, "/dev/sdc") {
			t.Errorf("a command touches the system disk: %q", joined)
		}
		if strings.Contains(joined, "/dev/sda") {
			t.Errorf("a command uses the kernel name, not the serial link: %q", joined)
		}
	}
}

func TestExecutorRefusesAVanishedDevice(t *testing.T) {
	dir := t.TempDir()
	writeApproval(t, dir, "approve "+string(OpWipe)+" serial=ZFL22EVQ commit="+testCommit+" iso="+testISO+"\n")
	m := machine()
	m.StateDir = dir
	// The by-id link no longer resolves to the disk: a `dd of=<link>` would
	// create a file instead of wiping. The executor must stop.
	ex := &fakeExec{failCheck: errors.New("no such device")}
	var out bytes.Buffer
	p := Plan(m, Request{Op: string(OpWipe), Commit: testCommit, ISO: testISO})
	if code := executeWith(&out, &out, dir, p, ex); code != 1 {
		t.Errorf("exit %d, want 1: %s", code, out.String())
	}
	if len(ex.cmds) != 0 {
		t.Errorf("commands ran despite a failed device check: %v", ex.cmds)
	}
	if !strings.Contains(out.String(), "no such device") {
		t.Errorf("the failure is not reported: %s", out.String())
	}
}

func TestExecutorRefusesAnUnapprovedPlan(t *testing.T) {
	dir := t.TempDir()
	m := machine()
	m.StateDir = dir
	ex := &fakeExec{}
	var out bytes.Buffer
	p := Plan(m, Request{Op: string(OpWipe), Commit: testCommit, ISO: testISO})
	if p.Allowed {
		t.Fatal("the plan was allowed without an approval")
	}
	if code := executeWith(&out, &out, dir, p, ex); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if len(ex.cmds) != 0 {
		t.Errorf("the executor ran commands for a refused plan: %v", ex.cmds)
	}
}

func TestExecutorProvisionResultsFormatsOnlyScratch(t *testing.T) {
	dir := t.TempDir()
	writeApproval(t, dir, "approve "+string(OpProvision)+" serial="+ScratchSerial+" commit="+testCommit+" iso="+testISO+"\n")
	m := machine()
	m.StateDir = dir
	ex := &fakeExec{}
	var out bytes.Buffer
	p := Plan(m, Request{Op: string(OpProvision), Commit: testCommit, ISO: testISO})
	if !p.Allowed {
		t.Fatalf("refused: %v", p.Refusals)
	}
	if code := executeWith(&out, &out, dir, p, ex); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if len(ex.verified) == 0 || !strings.Contains(ex.verified[0], ScratchSerial) {
		t.Errorf("verified = %v, want the scratch serial", ex.verified)
	}
	if len(ex.cmds) == 0 {
		t.Fatal("the executor ran nothing")
	}
	if len(ResultsLabel) > 11 {
		t.Fatalf("ResultsLabel %q is %d characters; vfat allows at most 11", ResultsLabel, len(ResultsLabel))
	}
	sawLabel := false
	for _, argv := range ex.cmds {
		joined := strings.Join(argv, " ")
		if !strings.Contains(joined, ScratchSerial) {
			t.Errorf("a provision command does not name the scratch disk by serial: %q", joined)
		}
		if strings.Contains(joined, TargetSerial) || strings.Contains(joined, SystemSerial) {
			t.Errorf("a provision command touched another lab disk: %q", joined)
		}
		if joined == "mkfs.vfat -F 32 -n "+ResultsLabel+" "+DevPath(m.Inventory[1]) {
			sawLabel = true
		}
	}
	if !sawLabel {
		t.Errorf("mkfs.vfat did not use the results label %q: %v", ResultsLabel, ex.cmds)
	}
	if _, err := os.Stat(ApprovalPath(dir)); !os.IsNotExist(err) {
		t.Errorf("the approval was not consumed: %v", err)
	}
	runs, err := listRuns(dir)
	if err != nil || len(runs) != 1 || runs[0].Status != RunDone {
		t.Fatalf("runs = %v, %v", runs, err)
	}
}

func TestExecutorStopsAtTheFirstFailure(t *testing.T) {
	dir := t.TempDir()
	writeApproval(t, dir, "approve "+string(OpWipe)+" serial=ZFL22EVQ commit="+testCommit+" iso="+testISO+"\n")
	m := machine()
	m.StateDir = dir
	ex := &fakeExec{fail: map[string]error{"wipefs": errTest}}
	var out bytes.Buffer
	p := Plan(m, Request{Op: string(OpWipe), Commit: testCommit, ISO: testISO})
	if !p.Allowed {
		t.Fatalf("refused: %v", p.Refusals)
	}
	if code := executeWith(&out, &out, dir, p, ex); code != 1 {
		t.Errorf("exit %d, want 1: %s", code, out.String())
	}
	last := ex.cmds[len(ex.cmds)-1]
	if last[0] != "wipefs" {
		t.Errorf("commands ran after the failure: %v", ex.cmds)
	}
	// The record says the run failed.
	runs, err := listRuns(dir)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %v, %v", runs, err)
	}
	if runs[0].Status != RunFailed {
		t.Errorf("record status = %s, want failed", runs[0].Status)
	}
}

type testErr struct{}

func (testErr) Error() string { return "boom" }

var errTest = testErr{}
