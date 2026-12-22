package hwlab

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	testCommit = "d4a415d000000000000000000000000000000000"
	testISO    = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
)

func op() Operation {
	return Operation{Kind: OpProvision, TargetSerial: TargetSerial, Commit: testCommit, ISO: testISO}
}

func TestParseApproval(t *testing.T) {
	op := string(OpProvision)
	good := "approve " + op + " serial=ZFL22EVQ commit=" + testCommit + " iso=" + testISO + "\n"
	a, err := ParseApproval(good)
	if err != nil {
		t.Fatal(err)
	}
	if a.Kind != OpProvision || a.TargetSerial != TargetSerial {
		t.Errorf("approval = %+v", a)
	}
	bad := []string{
		"",
		"approve\n",
		"approve " + op + "\n",                 // no target
		"approve " + op + " serial=ZFL22EVQ\n", // no commit
		"approve " + op + " serial=ZFL22EVQ commit=" + testCommit + "\n",                                         // no iso
		"ok " + op + " serial=ZFL22EVQ commit=" + testCommit + " iso=" + testISO + "\n",                          // not `approve`
		"approve " + op + " serial=ZFL22EVQ commit=nope iso=" + testISO + "\n",                                   // commit not hex
		"approve " + op + " serial=ZFL22EVQ commit=" + testCommit + " iso=sha256:xyz\n",                          // iso not a hash
		"approve " + op + " serial=ZFL22EVQ commit=" + testCommit + " iso=" + testISO + " extra\n",               // trailing junk
		"approve not-an-op serial=ZFL22EVQ commit=" + testCommit + " iso=" + testISO + "\n",                      // unknown op
		"approve " + op + " serial=ZFL22EVQ commit=" + testCommit + " iso=" + testISO + " wipe=yes\n",            // unknown field
		"approve " + op + " serial=ZFL22EVQ commit=" + testCommit + " iso=" + testISO + "\napprove " + op + "\n", // two lines
	}
	for _, b := range bad {
		if _, err := ParseApproval(b); err == nil {
			t.Errorf("ParseApproval accepted %q", b)
		}
	}
}

func TestRequireApprovalRefusesWithoutOne(t *testing.T) {
	dir := t.TempDir()
	o := op()
	// No approval file at all: refused, and the refusal says what for.
	errs := RequireApproval(dir, o)
	if len(errs) == 0 {
		t.Fatal("no approval file, but RequireApproval allowed the run")
	}
	joined := strings.Join(errs, " ")
	if !strings.Contains(joined, TargetSerial) || !strings.Contains(joined, string(OpProvision)) {
		t.Errorf("the refusal does not name the operation and target: %v", errs)
	}

	// An approval for another serial, another commit, or another op: refused.
	for name, text := range map[string]string{
		"serial": "approve " + string(OpProvision) + " serial=1919E18013E5 commit=" + testCommit + " iso=" + testISO + "\n",
		"commit": "approve " + string(OpProvision) + " serial=ZFL22EVQ commit=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa iso=" + testISO + "\n",
		"iso":    "approve " + string(OpProvision) + " serial=ZFL22EVQ commit=" + testCommit + " iso=sha256:2222222222222222222222222222222222222222222222222222222222222222\n",
		"kind":   "approve " + string(OpArmBoot) + " serial=ZFL22EVQ commit=" + testCommit + " iso=" + testISO + "\n",
	} {
		writeApproval(t, dir, text)
		if errs := RequireApproval(dir, o); len(errs) == 0 {
			t.Errorf("an approval with a wrong %s was accepted", name)
		}
	}

	// The exact approval: accepted, and one approval is for one operation.
	writeApproval(t, dir, "approve "+string(OpProvision)+" serial=ZFL22EVQ commit="+testCommit+" iso="+testISO+"\n")
	if errs := RequireApproval(dir, o); len(errs) != 0 {
		t.Fatalf("the exact approval was refused: %v", errs)
	}
	if errs := RequireApproval(dir, Operation{Kind: OpWipe, TargetSerial: TargetSerial, Commit: testCommit, ISO: testISO}); len(errs) == 0 {
		t.Error("the same approval authorised a different operation")
	}

	// Group/world readable: refused, since anyone could have edited it.
	writeApproval(t, dir, "approve "+string(OpProvision)+" serial=ZFL22EVQ commit="+testCommit+" iso="+testISO+"\n")
	if err := os.Chmod(ApprovalPath(dir), 0o644); err != nil {
		t.Fatal(err)
	}
	if errs := RequireApproval(dir, o); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "0600") {
		t.Errorf("a world-readable approval was accepted: %v", errs)
	}
}

func writeApproval(t *testing.T, dir, text string) {
	t.Helper()
	path := ApprovalPath(dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestApprovalExpires(t *testing.T) {
	dir := t.TempDir()
	writeApproval(t, dir, "approve "+string(OpProvision)+" serial=ZFL22EVQ commit="+testCommit+" iso="+testISO+"\n")
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(ApprovalPath(dir), old, old); err != nil {
		t.Fatal(err)
	}
	if errs := RequireApproval(dir, op()); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "expired") {
		t.Errorf("a 48h-old approval was accepted: %v", errs)
	}
}
