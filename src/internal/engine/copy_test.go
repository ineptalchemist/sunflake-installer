package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopyTreeKeepsModesAndMakesTheCopyWritable(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	os.MkdirAll(src+"/modules", 0o755)
	os.WriteFile(src+"/flake.nix", []byte("{ }\n"), 0o644)
	os.WriteFile(src+"/modules/disko.nix", []byte("{ }\n"), 0o644)
	os.Symlink("flake.nix", src+"/link.nix")
	// The medium is read-only.
	os.Chmod(src+"/flake.nix", 0o444)
	os.Chmod(src+"/modules/disko.nix", 0o555)
	os.Chmod(src+"/modules", 0o555)
	t.Cleanup(func() { os.Chmod(src+"/modules", 0o755) })

	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{
		"flake.nix":         0o644,
		"modules":           0o755,
		"modules/disko.nix": 0o755,
	} {
		info, err := os.Stat(filepath.Join(dst, path))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s: mode %o, want %o (the source mode plus the owner's write bits)", path, info.Mode().Perm(), want)
		}
	}
	target, err := os.Readlink(filepath.Join(dst, "link.nix"))
	if err != nil || target != "flake.nix" {
		t.Errorf("link.nix -> %q, %v", target, err)
	}
	b, _ := os.ReadFile(filepath.Join(dst, "flake.nix"))
	if string(b) != "{ }\n" {
		t.Errorf("copy content = %q", b)
	}
}

func TestReplaceTreeDoesNotMergeWithAnOlderCopy(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "deep", "copy")
	os.WriteFile(src+"/new", []byte("new"), 0o644)
	if err := replaceTree(src, dst); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(dst+"/stale", []byte("stale"), 0o644)
	if err := replaceTree(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst + "/stale"); !os.IsNotExist(err) {
		t.Error("replaceTree kept a file from the earlier copy")
	}
}

func TestWriteFileAndSecrets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "file")
	if err := writeFile(path, "hello\n", 0o644, 0o755); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	dirInfo, _ := os.Stat(filepath.Dir(path))
	if info.Mode().Perm() != 0o644 || dirInfo.Mode().Perm() != 0o755 {
		t.Errorf("modes %o / %o", info.Mode().Perm(), dirInfo.Mode().Perm())
	}
	// An existing wider mode is reset.
	os.Chmod(path, 0o666)
	if err := writeFile(path, "again\n", 0o644, 0o755); err != nil {
		t.Fatal(err)
	}
	info, _ = os.Stat(path)
	if info.Mode().Perm() != 0o644 {
		t.Errorf("mode after rewrite = %o", info.Mode().Perm())
	}

	secret := filepath.Join(dir, "s.pass")
	if err := writeSecret(secret, "open sesame"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(secret)
	info, _ = os.Stat(secret)
	if string(b) != "open sesame" || info.Mode().Perm() != 0o600 {
		t.Errorf("secret = %q, mode %o", b, info.Mode().Perm())
	}
	if dirInfo, _ = os.Stat(dir); dirInfo.Mode().Perm() != 0o755 {
		t.Errorf("writeSecret changed the directory mode to %o", dirInfo.Mode().Perm())
	}
	if err := writeSecret(secret, "two\nlines"); err == nil {
		t.Error("writeSecret accepted a newline")
	}
}

func TestReceiptSaysBootAsksForCryptrootOnly(t *testing.T) {
	r := Receipt("tower", testTable().Hosts["tower"])
	for _, want := range []string{
		"At boot you will be asked for the LUKS passphrase of `cryptroot` only.",
		"`vault` is not unlocked at boot, so /data is not mounted",
		"sudo systemctl start systemd-cryptsetup@vault.service && sudo mount /data",
		"sudo umount /data && sudo systemctl stop systemd-cryptsetup@vault.service",
		"`user`", "`root`", "rebuild home", "~/Projects/sunflake",
		"prebuilt desktop Home Manager environment",
		"Hyprland + Caelestia",
		"optional app and agent suite",
		"home-activation.log",
	} {
		if !strings.Contains(r, want) {
			t.Errorf("receipt is missing %q:\n%s", want, r)
		}
	}
	// The install collects both passphrases, but boot asks for one: the
	// receipt must not promise a vault prompt.
	for _, unwanted := range []string{"2 LUKS passphrases", "LUKS passphrases", "cryptroot, vault"} {
		if strings.Contains(r, unwanted) {
			t.Errorf("receipt still promises a boot prompt it will not get (%q):\n%s", unwanted, r)
		}
	}
}

func TestReceiptWithoutVaultDoesNotMentionUnlocking(t *testing.T) {
	h := *testTable().Hosts["tower"]
	h.LuksDevices = []string{"cryptroot"}
	r := Receipt("tower", &h)
	if !strings.Contains(r, "At boot you will be asked for the LUKS passphrase of `cryptroot` only.") {
		t.Errorf("receipt is missing the single boot prompt:\n%s", r)
	}
	if strings.Contains(r, "systemd-cryptsetup") || strings.Contains(r, "/data") {
		t.Errorf("a host without a vault gets vault instructions:\n%s", r)
	}
}

func TestReceiptForAnUnencryptedHostSkipsThePassphraseStep(t *testing.T) {
	h := *testTable().Hosts["tower"]
	h.LuksDevices = nil
	r := Receipt("tower-amd-plain", &h)
	for _, want := range []string{"tower-amd-plain", "`user`", "`root`", "rebuild home", "~/Projects/sunflake", "prebuilt desktop Home Manager environment", "optional app and agent suite"} {
		if !strings.Contains(r, want) {
			t.Errorf("receipt is missing %q:\n%s", want, r)
		}
	}
	for _, unwanted := range []string{"LUKS", "vault", "/data"} {
		if strings.Contains(r, unwanted) {
			t.Errorf("unencrypted receipt mentions %q:\n%s", unwanted, r)
		}
	}
}
