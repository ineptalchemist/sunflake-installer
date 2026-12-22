package hwlab

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestRunRecordRoundTrip(t *testing.T) {
	dir := t.TempDir()
	r := NewRun("tower-amd", "install")
	r.Commit = testCommit
	r.ISO = testISO
	r.TargetSerial = TargetSerial
	r.TargetModel = "ST2000DM008-2FR102"
	r.TargetPath = "/dev/sda"
	r.ScratchSerial = ScratchSerial
	r.ScratchPath = "/dev/sdb"
	r.SystemSerial = SystemSerial
	r.SystemPath = "/dev/sdc"
	r.InstallerPath = "/dev/sdd"
	r.UEFIEntry = "Boot0003"
	r.BootDepends = BootDependsInstaller

	r.Stage(StageInventory, "done", "3 disks")
	r.Stage(StagePreflight, "done", "allowed")
	if err := r.Save(dir); err != nil {
		t.Fatal(err)
	}

	// It is a real file, 0600, and it round-trips.
	path := RunPath(dir, r.ID)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("record mode = %04o, want 0600", info.Mode().Perm())
	}
	back, err := LoadRun(path)
	if err != nil {
		t.Fatal(err)
	}
	if back.ID != r.ID || back.Commit != testCommit || back.TargetSerial != TargetSerial ||
		back.TargetModel != "ST2000DM008-2FR102" || back.UEFIEntry != "Boot0003" || back.BootDepends != BootDependsInstaller {
		t.Errorf("round trip lost fields: %+v", back)
	}
	if len(back.Stages) != 2 || back.Stages[1].Stage != StagePreflight || back.Stages[1].Status != "done" {
		t.Errorf("stages = %+v", back.Stages)
	}
	if back.Started == "" {
		t.Error("no start time")
	}
	if back.BootID == "" {
		t.Error("no boot id")
	}
}

func TestRunStagesAreRecordedInOrder(t *testing.T) {
	r := NewRun("tower-amd", "install")
	r.Stage(StageInventory, "done", "ok")
	r.Stage(StagePreflight, "refused", "no approval")
	r.Stage(StageWipe, "skipped", "refused earlier")
	r.Fail("refused", "preflight refused: no approval")
	if r.Status != RunRefused {
		t.Errorf("status = %s, want refused", r.Status)
	}
	var names []string
	for _, s := range r.Stages {
		names = append(names, string(s.Stage))
	}
	if strings.Join(names, ",") != "inventory,preflight,wipe" {
		t.Errorf("stages = %v", names)
	}
	if r.Finished == "" {
		t.Error("no finish time")
	}
	// Every stage carries a time, so a slow or stuck stage is visible.
	for _, s := range r.Stages {
		if s.At == "" {
			t.Errorf("stage %s has no time", s.Stage)
		}
	}
}

func TestRunRecordHasNoSecrets(t *testing.T) {
	dir := t.TempDir()
	r := NewRun("tower-amd", "install")
	r.Notes = append(r.Notes, "cryptroot prompt appeared after 3s")
	r.Stage(StageWipe, "done", "formatted /dev/disk/by-id/ata-ST2000DM008-2FR102_ZFL22EVQ")
	if err := r.Save(dir); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(RunPath(dir, r.ID))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("the record is not JSON: %v", err)
	}
	for _, banned := range []string{"passphrase", "password", "keyfile", "luksKey"} {
		if _, ok := doc[banned]; ok {
			t.Errorf("the record has a %q field", banned)
		}
	}
}
