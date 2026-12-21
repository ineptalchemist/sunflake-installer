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

func TestReceiptMentionsThePassphrasesAndTheLogin(t *testing.T) {
	r := Receipt("tower", testTable().Hosts["tower"])
	for _, want := range []string{"2 LUKS passphrases", "cryptroot, vault", "`user`", "`root`", "rebuild home", "~/Projects/sunflake"} {
		if !strings.Contains(r, want) {
			t.Errorf("receipt is missing %q:\n%s", want, r)
		}
	}
}

func TestReceiptForAnUnencryptedHostSkipsThePassphraseStep(t *testing.T) {
	h := *testTable().Hosts["tower"]
	h.LuksDevices = nil
	r := Receipt("tower-amd-plain", &h)
	for _, want := range []string{"tower-amd-plain", "`user`", "`root`", "rebuild home", "~/Projects/sunflake"} {
		if !strings.Contains(r, want) {
			t.Errorf("receipt is missing %q:\n%s", want, r)
		}
	}
	if strings.Contains(r, "LUKS") {
		t.Errorf("unencrypted receipt mentions LUKS:\n%s", r)
	}
}
