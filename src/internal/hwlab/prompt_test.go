package hwlab

import (
	"strings"
	"testing"
)

// A serial transcript of an initrd unlock, as a capture would hold it: the
// kernel and systemd lines interleaved with the prompt, which ends without a
// newline. The exact stage-1 wording varies with systemd's version, so the
// parser only relies on the stable words.
const transcriptUnlocked = `[    1.208301] Run /init as init process
[    3.110004] systemd[1]: Starting Cryptography Setup for cryptroot...
[    3.110442] Please enter passphrase for disk main-cryptroot (cryptroot): 
[   14.201117] systemd-cryptsetup[412]: Passphrase incorrect, please try again: 
[   22.882010] Please enter passphrase for disk main-cryptroot (cryptroot): 
[   25.004422] systemd[1]: Finished Cryptography Setup for cryptroot.
[   25.004900] systemd[1]: Reached target Cryptsetup.
`

const transcriptTimeout = `[    2.900112] systemd[1]: Starting Cryptography Setup for cryptroot...
[    2.900442] Please enter passphrase for disk main-cryptroot (cryptroot): 
[  122.301117] systemd-cryptsetup[412]: Timed out waiting for passphrase.
[  122.501117] systemd[1]: Welcome to emergency mode! After logging in, type "journalctl -xb" to view
`

func TestParsePromptLogUnlocked(t *testing.T) {
	rec := ParsePromptLog(transcriptUnlocked, "cryptroot")
	if rec.Outcome != "unlocked" {
		t.Errorf("outcome = %q, want unlocked", rec.Outcome)
	}
	if rec.Attempts != 2 {
		t.Errorf("attempts = %d, want 2 (wrong, then right)", rec.Attempts)
	}
	// The prompt appeared 3.110s after boot, and the retry 22.88s.
	if rec.AppearedAfter < 3 || rec.AppearedAfter > 4 {
		t.Errorf("appearedAfter = %v, want ~3.1", rec.AppearedAfter)
	}
	if rec.UnlockedAfter < 25 || rec.UnlockedAfter > 26 {
		t.Errorf("unlockedAfter = %v, want ~25", rec.UnlockedAfter)
	}
	if rec.Device != "cryptroot" {
		t.Errorf("device = %q", rec.Device)
	}
}

func TestParsePromptLogTimeout(t *testing.T) {
	rec := ParsePromptLog(transcriptTimeout, "cryptroot")
	if rec.Outcome != "timeout" {
		t.Errorf("outcome = %q, want timeout", rec.Outcome)
	}
	if rec.TimeoutAfter < 122 || rec.TimeoutAfter > 123 {
		t.Errorf("timeoutAfter = %v, want ~122", rec.TimeoutAfter)
	}
	if !strings.Contains(rec.Note, "emergency") {
		t.Errorf("the emergency-mode transition is not recorded: %+v", rec)
	}
}

func TestParsePromptLogHiddenPrompt(t *testing.T) {
	// A boot that never showed a prompt line: the run record must say the
	// prompt was never seen, not that it timed out.
	rec := ParsePromptLog("[ 1.0] Run /init as init process\n[ 9.0] Reached target Basic System.\n", "cryptroot")
	if rec.Outcome != "unknown" || rec.PromptSeen {
		t.Errorf("rec = %+v, want no prompt seen", rec)
	}
}

func TestParsePromptLogMatchesOnlyItsDevice(t *testing.T) {
	// vault's prompt must not be counted as cryptroot's.
	text := "[ 3.0] Starting Cryptography Setup for vault...\n[ 3.1] Please enter passphrase for disk main-vault (vault): \n"
	rec := ParsePromptLog(text, "cryptroot")
	if rec.PromptSeen {
		t.Errorf("cryptroot's record saw vault's prompt: %+v", rec)
	}
	rec = ParsePromptLog(text, "vault")
	if !rec.PromptSeen {
		t.Errorf("vault's record missed its prompt: %+v", rec)
	}
}
