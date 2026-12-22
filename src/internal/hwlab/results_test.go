package hwlab

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMirrorResults(t *testing.T) {
	state := t.TempDir()
	results := t.TempDir() // the mounted results filesystem on sdb
	r := NewRun("tower-amd", "install")
	r.TargetSerial = TargetSerial
	r.Stage(StageWipe, "done", "formatted the target")
	if err := r.Save(state); err != nil {
		t.Fatal(err)
	}
	art := filepath.Join(state, "runs", r.ID)
	writeFile(t, filepath.Join(art, "console.txt"), transcriptUnlocked)

	if err := MirrorResults(state, results, r.ID, nil); err != nil {
		t.Fatal(err)
	}
	// The record and the artifact are both on the results filesystem, under
	// the run's id, and readable after a reboot.
	mirrored := filepath.Join(results, r.ID)
	back, err := LoadRun(filepath.Join(mirrored, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if back.ID != r.ID || back.TargetSerial != TargetSerial {
		t.Errorf("mirrored record = %+v", back)
	}
	if _, err := os.Stat(filepath.Join(mirrored, "console.txt")); err != nil {
		t.Errorf("the artifact was not mirrored: %v", err)
	}

	// A secret in an artifact stops the mirror entirely: nothing is left
	// behind that a later reader could pick up.
	writeFile(t, filepath.Join(art, "leaky.log"), "typed: cryptroot-unlock-a1\n")
	err = MirrorResults(state, results, r.ID, []string{"cryptroot-unlock-a1"})
	if err == nil {
		t.Fatal("a leaky artifact was mirrored")
	}
	if !strings.Contains(err.Error(), "leaky.log") {
		t.Errorf("the refusal does not name the file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mirrored, "leaky.log")); err == nil {
		t.Error("the leaky artifact landed on the results filesystem")
	}
}

func TestMirrorResultsRefusesAnUnsafeDestination(t *testing.T) {
	state := t.TempDir()
	r := NewRun("tower-amd", "install")
	if err := r.Save(state); err != nil {
		t.Fatal(err)
	}
	// The results mount is the system disk's tree: refused.
	if err := MirrorResults(state, "/", r.ID, nil); err == nil {
		t.Error("mirrored results onto /")
	}
	// Not a directory: refused.
	if err := MirrorResults(state, filepath.Join(state, "nope"), r.ID, nil); err == nil {
		t.Error("mirrored into a missing directory")
	}
}

func TestResultsDeviceIsTheScratchDiskOnly(t *testing.T) {
	m := machine()
	d, err := ResultsDisk(m.Inventory)
	if err != nil {
		t.Fatal(err)
	}
	if d.Serial != ScratchSerial {
		t.Errorf("results disk = %+v, want the scratch disk", d)
	}
	// With no scratch disk there is no results disk -- never a fallback to
	// another one.
	if _, err := ResultsDisk(Inventory(fixtureDisks()[:1], "sdd", fixtureByID())); err == nil {
		t.Error("ResultsDisk fell back to a disk that is not the scratch one")
	}
}
