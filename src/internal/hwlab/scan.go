package hwlab

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The scanner is the last gate before a log or an artifact is kept: saved
// evidence is useful, but a passphrase, a raw LUKS header or key material in
// it would make it dangerous. It is deliberately blunt -- a false positive
// costs a redacted line, a false negative leaks a secret.
var secretPatterns = []*regexp.Regexp{
	// Answers files and env-style assignments.
	regexp.MustCompile(`(?i)(luksPassphrases|passphrase|password|keyfile|luksKey|master ?key)\s*[:=]`),
	// Key material files the runner or installer writes.
	regexp.MustCompile(`/run/sunflake/luks-[A-Za-z0-9_-]+\.pass`),
	// PEM private keys, OpenSSH keys.
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	// A cryptsetup header dump or its key slots.
	regexp.MustCompile(`(?i)LUKS header information`),
	regexp.MustCompile(`(?i)^\s*keyslots:`),
	regexp.MustCompile(`(?i)cryptsetup luksDump`),
}

// luksMagic is the on-disk magic of a LUKS header: the first bytes of a raw
// header dump.
var luksMagic = []byte("LUKS\xba\xbe")

// ScanText reports the reasons text must not be kept, given the passphrases
// of this run. It never prints the secret itself, only where and what kind.
func ScanText(text string, secrets []string) []string {
	var found []string
	for _, s := range secrets {
		if s != "" && strings.Contains(text, s) {
			found = append(found, "a LUKS/account passphrase of this run appears verbatim")
			break
		}
	}
	for _, re := range secretPatterns {
		if loc := re.FindString(text); loc != "" {
			found = append(found, fmt.Sprintf("text matches %q", re.String()))
		}
	}
	return found
}

// ScanBytes is ScanText for a file's bytes, plus the binary LUKS magic.
func ScanBytes(data []byte, secrets []string) []string {
	found := ScanText(string(data), secrets)
	if len(data) >= len(luksMagic) && string(data[:len(luksMagic)]) == string(luksMagic) {
		found = append(found, "the file starts with the LUKS header magic")
	}
	return found
}

// ScanDir scans every regular file under dir; the returned reasons name the
// file. The caller refuses to attach or persist a directory with reasons.
func ScanDir(dir string, secrets []string) []string {
	var files []string
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			files = append(files, path)
		}
		return nil
	})
	sort.Strings(files)
	var found []string
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			found = append(found, fmt.Sprintf("%s: unreadable (%v)", path, err))
			continue
		}
		for _, reason := range ScanBytes(data, secrets) {
			found = append(found, fmt.Sprintf("%s: %s", path, reason))
		}
	}
	return found
}
