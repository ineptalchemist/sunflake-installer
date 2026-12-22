package hwlab

import (
	"strings"
	"testing"
)

func TestArmBootRecordsTheEntryAndDependency(t *testing.T) {
	dir := t.TempDir()
	m := machine()
	m.StateDir = dir
	m.UEFI = UEFIState{
		Entries: []BootEntry{
			{Number: "0001", Description: "Linux Boot Manager", Active: true},
			{Number: "0015", Description: "UEFI: PNY USB 3.2.1 FD", Active: true},
		},
		Order: "0001,0015",
	}
	p := Plan(m, Request{Op: string(OpArmBoot), ArmEntry: "0015", Commit: testCommit, ISO: testISO})
	if !p.Allowed {
		t.Fatalf("refused: %v", p.Refusals)
	}
	if p.Run.UEFIEntry != "0015" {
		t.Errorf("run records UEFIEntry = %q, want 0015", p.Run.UEFIEntry)
	}
	if p.Run.BootDepends != BootDependsOneShot {
		t.Errorf("run records BootDepends = %q, want %q", p.Run.BootDepends, BootDependsOneShot)
	}
	// The plan says the installed-disk boot is a separate step with no
	// installer medium.
	var joined []string
	for _, s := range p.Steps {
		joined = append(joined, s.Detail)
	}
	text := strings.Join(joined, "\n")
	if !strings.Contains(text, "BootNext=0015") {
		t.Errorf("the plan does not arm the entry:\n%s", text)
	}
	if !strings.Contains(text, "one boot") {
		t.Errorf("the plan does not say the arm is one boot:\n%s", text)
	}
}
