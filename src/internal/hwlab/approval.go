package hwlab

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// OpKind is one of the runner's fixed operations. A kanban worker can only
// ask for one of these by name; there is no way to ask for an arbitrary
// command, a raw disk, or a reboot.
type OpKind string

// The fixed operations that can change the machine. Inventory and dry-run
// are read-only and need no approval.
const (
	// OpProvision creates the results filesystem on the scratch disk.
	OpProvision OpKind = "provision-results"
	// OpWipe destroys the target disk's contents (the encrypted install's
	// first step). It is a format, not a secure erase.
	OpWipe OpKind = "wipe-target"
	// OpInstall runs the installer on the target disk.
	OpInstall OpKind = "install"
	// OpArmBoot arms the one-shot boot into the test image.
	OpArmBoot OpKind = "arm-boot"
)

// destructive reports whether an operation changes a disk.
func (k OpKind) destructive() bool {
	switch k {
	case OpProvision, OpWipe, OpInstall:
		return true
	}
	return false
}

// KnownOp maps a string from the command line to an OpKind.
func KnownOp(s string) (OpKind, bool) {
	for _, k := range []OpKind{OpProvision, OpWipe, OpInstall, OpArmBoot} {
		if string(k) == s {
			return k, true
		}
	}
	return "", false
}

// Operation is one request: what to do, to which disk, for which build.
type Operation struct {
	Kind         OpKind
	TargetSerial string
	Commit       string // the sunflake-installer commit the ISO was built from
	ISO          string // the ISO's hash, "sha256:<hex>"
}

// String is the canonical one-line form an approval must match.
func (o Operation) String() string {
	return fmt.Sprintf("%s serial=%s commit=%s iso=%s", o.Kind, o.TargetSerial, o.Commit, o.ISO)
}

// Approval is a recorded human authorization for one operation.
type Approval struct {
	Kind         OpKind
	TargetSerial string
	Commit       string
	ISO          string
}

// MaxApprovalAge is how long an approval stays valid. One approval is for
// one operation, and a stale one should not authorise a later run.
const MaxApprovalAge = 24 * time.Hour

var (
	commitPattern = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	isoPattern    = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// ParseApproval reads an approval file. The format is exactly one line:
//
//	approve <op> serial=<serial> commit=<hex> iso=sha256:<hex>
func ParseApproval(text string) (Approval, error) {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != 1 {
		return Approval{}, fmt.Errorf("an approval is exactly one line, got %d", len(lines))
	}
	fields := strings.Fields(lines[0])
	if len(fields) != 5 || fields[0] != "approve" {
		return Approval{}, fmt.Errorf("an approval reads `approve <op> serial=<serial> commit=<hex> iso=sha256:<hex>`")
	}
	kind, ok := KnownOp(fields[1])
	if !ok {
		return Approval{}, fmt.Errorf("unknown operation %q", fields[1])
	}
	a := Approval{Kind: kind}
	for _, f := range fields[2:] {
		key, value, _ := strings.Cut(f, "=")
		switch key {
		case "serial":
			a.TargetSerial = value
		case "commit":
			a.Commit = value
		case "iso":
			a.ISO = value
		default:
			return Approval{}, fmt.Errorf("unknown field %q", key)
		}
	}
	switch {
	case a.TargetSerial == "":
		return Approval{}, fmt.Errorf("the approval does not name the target serial")
	case !commitPattern.MatchString(a.Commit):
		return Approval{}, fmt.Errorf("commit %q is not a git hash", a.Commit)
	case !isoPattern.MatchString(a.ISO):
		return Approval{}, fmt.Errorf("iso %q is not sha256:<hex>", a.ISO)
	}
	return a, nil
}

// ApprovalPath is where the approval for a run lives: under the state
// directory, 0600, written by a human and deleted after the run.
func ApprovalPath(stateDir string) string { return stateDir + "/approval" }

// RequireApproval checks that stateDir holds a valid approval for exactly o:
// same operation, target serial, commit and ISO, not older than
// MaxApprovalAge, and mode 0600. It returns the refusal messages.
func RequireApproval(stateDir string, o Operation) []string {
	path := ApprovalPath(stateDir)
	info, err := os.Stat(path)
	if err != nil {
		return []string{fmt.Sprintf("no recorded human approval at %s for `%s`", path, o)}
	}
	if info.Mode().Perm()&0o077 != 0 {
		return []string{fmt.Sprintf("%s is mode %04o; an approval must be 0600", path, info.Mode().Perm())}
	}
	if age := time.Since(info.ModTime()); age > MaxApprovalAge {
		return []string{fmt.Sprintf("the approval at %s expired (%.0fh old, max %dh)", path, age.Hours(), int(MaxApprovalAge.Hours()))}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return []string{fmt.Sprintf("reading %s: %v", path, err)}
	}
	a, err := ParseApproval(string(data))
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", path, err)}
	}
	var errs []string
	if a.Kind != o.Kind {
		errs = append(errs, fmt.Sprintf("the approval is for %s, not %s", a.Kind, o.Kind))
	}
	if a.TargetSerial != o.TargetSerial {
		errs = append(errs, fmt.Sprintf("the approval is for serial %s, not %s", a.TargetSerial, o.TargetSerial))
	}
	if a.Commit != o.Commit {
		errs = append(errs, fmt.Sprintf("the approval is for commit %s, not %s", a.Commit, o.Commit))
	}
	if a.ISO != o.ISO {
		errs = append(errs, fmt.Sprintf("the approval is for iso %s, not %s", a.ISO, o.ISO))
	}
	return errs
}
