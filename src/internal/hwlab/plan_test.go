package hwlab

import (
	"strings"
	"testing"
)

// machine is a fixture of the lab as the runner sees it.
func machine() Machine {
	return Machine{
		Inventory: Inventory(fixtureDisks(), "sdd", fixtureByID()),
	}
}

func TestPlanInventory(t *testing.T) {
	p := Plan(machine(), Request{Op: "inventory"})
	if p.Writes {
		t.Error("inventory is planned with writes")
	}
	if !p.Allowed {
		t.Errorf("inventory is refused: %v", p.Refusals)
	}
	// One line per disk, each by serial, and no step that acts.
	var serials []string
	for _, s := range p.Steps {
		if s.Kind != "inventory" {
			t.Errorf("inventory planned a %s step", s.Kind)
		}
		serials = append(serials, s.Detail)
	}
	for _, want := range []string{TargetSerial, ScratchSerial, SystemSerial} {
		if !strings.Contains(strings.Join(serials, "\n"), want) {
			t.Errorf("the inventory does not list serial %s: %v", want, serials)
		}
	}
}

func TestPlanRefusesWithoutApproval(t *testing.T) {
	dir := t.TempDir()
	m := machine()
	m.StateDir = dir
	p := Plan(m, Request{Op: string(OpWipe), Commit: testCommit, ISO: testISO})
	if p.Allowed {
		t.Fatal("a wipe is planned without an approval")
	}
	joined := strings.Join(p.Refusals, " ")
	if !strings.Contains(joined, "approval") || !strings.Contains(joined, TargetSerial) {
		t.Errorf("refusals = %v", p.Refusals)
	}
	// The destructive steps are still shown, so the dry-run says what the
	// run would do, but each is marked refused.
	var wipe *PlannedStep
	for i := range p.Steps {
		if strings.Contains(p.Steps[i].Kind, "wipe") {
			wipe = &p.Steps[i]
		}
	}
	if wipe == nil {
		t.Fatalf("the dry-run hides the wipe: %+v", p.Steps)
	}
	if wipe.Allowed {
		t.Error("the wipe step is allowed without an approval")
	}
}

func TestPlanWipeWithApproval(t *testing.T) {
	dir := t.TempDir()
	writeApproval(t, dir, "approve "+string(OpWipe)+" serial=ZFL22EVQ commit="+testCommit+" iso="+testISO+"\n")
	m := machine()
	m.StateDir = dir
	p := Plan(m, Request{Op: string(OpWipe), Commit: testCommit, ISO: testISO})
	if !p.Allowed {
		t.Fatalf("an approved wipe is refused: %v", p.Refusals)
	}
	var sawTarget bool
	for _, s := range p.Steps {
		// The inventory lines are read-only discovery: they may name any
		// disk. Only a step that acts may not be allowed to touch sdc.
		writes := s.Kind == "wipe" || s.Kind == "wipe-partition" || s.Kind == "install" || s.Kind == "boot-check" ||
			s.Kind == "provision-results"
		if writes && s.Allowed && strings.Contains(s.Detail, SystemSerial) {
			t.Errorf("a write step is allowed to touch the system disk: %+v", s)
		}
		if s.Allowed && strings.Contains(s.Detail, TargetSerial) {
			sawTarget = true
		}
	}
	if !sawTarget {
		t.Errorf("no step names the target: %+v", p.Steps)
	}
}

func TestPlanWipeRefusesWhenTargetNotThere(t *testing.T) {
	dir := t.TempDir()
	writeApproval(t, dir, "approve "+string(OpWipe)+" serial=ZFL22EVQ commit="+testCommit+" iso="+testISO+"\n")
	m := machine()
	m.StateDir = dir
	// Only the system disk and the USB: no target.
	m.Inventory = Inventory(fixtureDisks()[2:], "sdd", fixtureByID())
	p := Plan(m, Request{Op: string(OpWipe), Commit: testCommit, ISO: testISO})
	if p.Allowed {
		t.Fatal("a wipe is planned with no target disk present")
	}
}

func TestPlanRefusesTheSystemDiskAlways(t *testing.T) {
	dir := t.TempDir()
	writeApproval(t, dir, "approve "+string(OpWipe)+" serial=1919E18013E5 commit="+testCommit+" iso="+testISO+"\n")
	m := machine()
	m.StateDir = dir
	// Even with an approval naming the system disk, it is refused.
	p := Plan(m, Request{Op: string(OpWipe), TargetSerial: SystemSerial, Commit: testCommit, ISO: testISO})
	if p.Allowed {
		t.Fatal("the system disk was allowed as a target")
	}
}

func TestPlanArmBoot(t *testing.T) {
	dir := t.TempDir()
	m := machine()
	m.StateDir = dir
	m.UEFI = UEFIState{
		Entries: []BootEntry{
			{Number: "0001", Description: "Linux Boot Manager", Active: true},
			{Number: "0003", Description: "UEFI OS: PNY USB", Active: true},
		},
		Order: "0001,0003",
	}
	p := Plan(m, Request{Op: string(OpArmBoot), ArmEntry: "0003", Commit: testCommit, ISO: testISO})
	if !p.Allowed {
		t.Fatalf("arming an existing entry is refused: %v", p.Refusals)
	}
	// A one-shot entry that is not there is refused.
	p = Plan(m, Request{Op: string(OpArmBoot), ArmEntry: "0009", Commit: testCommit, ISO: testISO})
	if p.Allowed {
		t.Error("arming a missing entry was allowed")
	}
	// Arming is not a disk write, but it does change the firmware: it
	// needs the approval too.
	if p.Writes {
		t.Error("arming is planned as a disk write")
	}
}

func TestRenderPlanMentionsSafety(t *testing.T) {
	dir := t.TempDir()
	m := machine()
	m.StateDir = dir
	out := RenderPlan(Plan(m, Request{Op: string(OpWipe), Commit: testCommit, ISO: testISO}))
	for _, want := range []string{
		"sda", "ZFL22EVQ", "sdb", "PNY061822391501054BE", "sdc", "1919E18013E5",
		"REFUSED", "approval", "not a secure erase",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the dry-run transcript does not mention %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "passphrase=") || strings.Contains(out, "password=") {
		t.Errorf("the transcript prints a secret:\n%s", out)
	}
}
