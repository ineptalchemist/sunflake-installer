// Package answers holds what the TUI asked and the engine installs from.
//
// An answers file carries the LUKS passphrases and both account passwords in
// clear, so it lives only in /run/sunflake (mode 0600) and the TUI deletes it
// as soon as the engine has run. Nothing in this package prints a secret:
// Answers.String is redacted, and Validate returns messages that never quote
// the values it rejects.
package answers

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"sunflake/installer/internal/hosts"
)

// Answers is the engine's input. The JSON shape is fixed by
// plan/sunflake-installer-v3-plan.md.
type Answers struct {
	Host            string            `json:"host"`
	Disk            string            `json:"disk"`
	Confirm         string            `json:"confirm"`
	LuksPassphrases map[string]string `json:"luksPassphrases"`
	RootPassword    string            `json:"rootPassword"`
	UserPassword    string            `json:"userPassword"`
}

// ExpectedConfirm is the exact text `confirm` must hold for disk.
func ExpectedConfirm(disk string) string {
	return "WIPE " + disk
}

// Load reads the answers file at path.
func Load(path string) (Answers, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Answers{}, fmt.Errorf("reading the answers file: %w", err)
	}
	var a Answers
	if err := json.Unmarshal(data, &a); err != nil {
		return Answers{}, fmt.Errorf("answers file %s is not valid JSON: %w", path, err)
	}
	return a, nil
}

// Write saves a as JSON with mode 0600. An existing file is reopened and its
// mode reset, so a umask or an earlier run cannot leave it readable.
func Write(path string, a Answers) error {
	data, err := json.Marshal(a)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	_, err = f.Write(data)
	return err
}

// InsecureMode reports whether a file mode lets group or others read it.
func InsecureMode(mode os.FileMode) bool {
	return mode.Perm()&0o077 != 0
}

// Validate checks the answers against the host table. The returned messages
// are pre-flight refusals. It does not look at the machine, so it needs no
// disk or lsblk data; see engine.CheckDisk for those rules.
func Validate(a Answers, table *hosts.Table) []string {
	var errs []string
	if a.Host == "" {
		return append(errs, "no host chosen")
	}
	h, ok := table.Host(a.Host)
	if !ok {
		known := strings.Join(table.Names(), ", ")
		return append(errs, fmt.Sprintf("host %q is not in the host table (known: %s)", a.Host, known))
	}
	if err := h.Installable(); err != nil {
		errs = append(errs, err.Error())
	}
	if a.Disk == "" {
		errs = append(errs, "no disk chosen")
	} else if a.Confirm != ExpectedConfirm(a.Disk) {
		errs = append(errs, fmt.Sprintf("confirm is not exactly %q", ExpectedConfirm(a.Disk)))
	}
	for _, name := range h.LuksDevices {
		errs = append(errs, checkSecret("passphrase for LUKS device "+name, a.LuksPassphrases[name])...)
	}
	if secretErrs := checkSecret("root password", a.RootPassword); len(secretErrs) > 0 {
		errs = append(errs, secretErrs...)
	}
	if secretErrs := checkSecret("user password", a.UserPassword); len(secretErrs) > 0 {
		errs = append(errs, secretErrs...)
	}
	return errs
}

func checkSecret(what, value string) []string {
	switch {
	case value == "":
		return []string{"the " + what + " is empty"}
	case strings.ContainsAny(value, "\n\r"):
		// The engine hands the value to a program one line at a time.
		return []string{"the " + what + " must not contain a newline"}
	}
	return nil
}

// String is a redacted view for logs and error messages.
func (a Answers) String() string {
	return fmt.Sprintf("host=%s disk=%s confirm=%q luks=%s rootPassword=%s userPassword=%s",
		a.Host, a.Disk, a.Confirm, redacted(len(a.LuksPassphrases)), redacted(len(a.RootPassword)), redacted(len(a.UserPassword)))
}

func redacted(n int) string {
	if n == 0 {
		return "<unset>"
	}
	return "<redacted>"
}
