package hwlab

import (
	"os"
	"strings"
	"testing"
)

func TestCLIRecordPrompt(t *testing.T) {
	p := cliPaths(t, machine())
	r := NewRun("tower-amd", "install")
	r.TargetSerial = TargetSerial
	if err := r.Save(p.StateDir); err != nil {
		t.Fatal(err)
	}
	transcript := p.StateDir + "/console.txt"
	writeFile(t, transcript, transcriptUnlocked)

	code, out := runCLI(t, p, "record-prompt", "--run", r.ID, "--device", "cryptroot", "--transcript", transcript)
	if code != 0 {
		t.Fatalf("record-prompt exited %d:\n%s", code, out)
	}
	back, err := LoadRun(RunPath(p.StateDir, r.ID))
	if err != nil {
		t.Fatal(err)
	}
	if back.Prompt == nil || back.Prompt.Outcome != "unlocked" || back.Prompt.Attempts != 2 {
		t.Errorf("prompt = %+v", back.Prompt)
	}
	// The console transcript is kept as an artifact, but only after the
	// secret scan: this one holds no secret.
	kept := p.StateDir + "/runs/" + r.ID + "/console.txt"
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("the transcript was not kept: %v", err)
	}

	// A transcript holding a passphrase is refused and not kept. The
	// passphrases come from the run's 0600 secrets file, never argv.
	if err := os.WriteFile(SecretsPath(p.StateDir, r.ID), []byte("cryptroot-unlock-a1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	leaky := p.StateDir + "/leaky.txt"
	writeFile(t, leaky, transcriptUnlocked+"typed: cryptroot-unlock-a1\n")
	code, out = runCLI(t, p, "record-prompt", "--run", r.ID, "--device", "cryptroot", "--transcript", leaky)
	if code != 1 {
		t.Errorf("a leaky transcript exited %d, want 1:\n%s", code, out)
	}
	if !strings.Contains(out, "refused") || !strings.Contains(out, "passphrase") {
		t.Errorf("the refusal does not say why:\n%s", out)
	}
	if _, err := os.Stat(p.StateDir + "/runs/" + r.ID + "/leaky.txt"); err == nil {
		t.Error("the leaky transcript was kept")
	}
	// A secrets file others can read is a refusal, not a silent skip.
	if err := os.Chmod(SecretsPath(p.StateDir, r.ID), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _ := runCLI(t, p, "record-prompt", "--run", r.ID, "--device", "cryptroot", "--transcript", transcript); code != 1 {
		t.Error("a world-readable secrets file was used")
	}
}

func TestCLIRecordPromptRejectsABadDevice(t *testing.T) {
	p := cliPaths(t, machine())
	r := NewRun("tower-amd", "install")
	if err := r.Save(p.StateDir); err != nil {
		t.Fatal(err)
	}
	transcript := p.StateDir + "/console.txt"
	writeFile(t, transcript, transcriptUnlocked)
	// A device name becomes a path in the artifact dir: it must stay a word.
	if code, _ := runCLI(t, p, "record-prompt", "--run", r.ID, "--device", "../../etc/shadow", "--transcript", transcript); code != 2 {
		t.Errorf("a traversal device name was accepted")
	}
}
