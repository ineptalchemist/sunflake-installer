package hwlab

import (
	"strings"
	"testing"
)

func TestScanTextFindsSecrets(t *testing.T) {
	secrets := []string{"cryptroot-unlock-a1", "vault-unlock-b2"}
	cases := map[string]string{
		"a passphrase in a log line": "Enter passphrase for cryptroot: cryptroot-unlock-a1\n",
		"a passphrase mid-line":      "wrong passphrase vault-unlock-b2, try again\n",
		"an env-style assignment":    "LUKS_PASSPHRASE=cryptroot-unlock-a1\n",
		"an answers json":            `{"luksPassphrases":{"cryptroot":"cryptroot-unlock-a1"}}`,
		"a keyfile path":             "/run/sunflake/luks-cryptroot.pass\n",
		"a cryptsetup header dump":   "LUKS header information\nVersion:        2\n",
		"a key material dump":        "keyslots:\n  0: luks2\n",
		"a master key":               "master key: 0011223344556677\n",
		"an ssh private key":         "-----BEGIN OPENSSH PRIVATE KEY-----\n",
	}
	for name, text := range cases {
		if got := ScanText(text, secrets); len(got) == 0 {
			t.Errorf("%s was not found in %q", name, text)
		}
	}
	// The bundled binary magic, which is what a raw header dump starts with.
	header := append([]byte("LUKS\xba\xbe"), make([]byte, 60)...)
	if got := ScanBytes(header, nil); len(got) == 0 {
		t.Error("a LUKS header was not recognised")
	}
}

func TestScanTextPassesCleanText(t *testing.T) {
	clean := strings.Join([]string{
		"==> [1/9] Partition",
		"$ disko --mode destroy,format,mount --yes-wipe-all-disks /run/sunflake/disk.nix",
		"Enter passphrase for cryptroot:       # the prompt, not the value",
		"device /dev/disk/by-id/ata-ST2000DM008-2FR102_ZFL22EVQ formatted",
		"cryptroot prompt appeared after 3.2s",
	}, "\n")
	if got := ScanText(clean, []string{"cryptroot-unlock-a1"}); len(got) != 0 {
		t.Errorf("clean text flagged: %v", got)
	}
}

func TestScanArtifactDir(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir+"/run.log", "all good\n")
	writeFile(t, dir+"/console.txt", "prompt: Enter passphrase for cryptroot:\n")
	if got := ScanDir(dir, []string{"cryptroot-unlock-a1"}); len(got) != 0 {
		t.Errorf("clean artifacts flagged: %v", got)
	}
	writeFile(t, dir+"/bad.log", "typed: cryptroot-unlock-a1\n")
	got := ScanDir(dir, []string{"cryptroot-unlock-a1"})
	if len(got) == 0 || !strings.Contains(got[0], "bad.log") {
		t.Errorf("a secret in an artifact was not found: %v", got)
	}
}
