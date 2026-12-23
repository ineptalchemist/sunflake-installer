package answers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sunflake/installer/internal/hosts"
)

func table() *hosts.Table {
	return &hosts.Table{
		PrivateInputs: []string{"buddybox"},
		Hosts: map[string]*hosts.Host{
			"tower": {
				DiskoConfig:    "modules/hosts/tower/_disko.nix",
				HardwareConfig: "modules/hosts/tower/_hardware-configuration.nix",
				LuksDevices:    []string{"cryptroot", "vault"},
				Passwords:      "firstboot",
				DesktopHome:    "user@tower-desktop",
			},
			"locked": {
				DiskoConfig:    "d.nix",
				HardwareConfig: "h.nix",
				LuksDevices:    []string{"cryptroot"},
				Passwords:      "sops",
				DesktopHome:    "user@locked-desktop",
			},
		},
	}
}

func goodAnswers() Answers {
	return Answers{
		Host:            "tower",
		Disk:            "/dev/nvme0n1",
		Confirm:         "WIPE /dev/nvme0n1",
		LuksPassphrases: map[string]string{"cryptroot": "a", "vault": "b"},
		RootPassword:    "r",
		UserPassword:    "u",
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Answers)
		want []string
	}{
		{name: "complete", edit: func(*Answers) {}},
		{
			name: "unknown host",
			edit: func(a *Answers) { a.Host = "server" },
			want: []string{`host "server" is not in the host table (known: locked, tower)`},
		},
		{
			name: "no host",
			edit: func(a *Answers) { a.Host = "" },
			want: []string{"no host chosen"},
		},
		{
			name: "password mode the engine cannot do",
			edit: func(a *Answers) { a.Host = "locked"; a.Confirm = "WIPE /dev/nvme0n1" },
			want: []string{`host uses passwords = "sops"; this installer only implements "firstboot"`},
		},
		{
			name: "wrong confirm",
			edit: func(a *Answers) { a.Confirm = "wipe /dev/nvme0n1" },
			want: []string{`confirm is not exactly "WIPE /dev/nvme0n1"`},
		},
		{
			name: "no disk",
			edit: func(a *Answers) { a.Disk = ""; a.Confirm = "" },
			want: []string{"no disk chosen"},
		},
		{
			name: "missing passphrase",
			edit: func(a *Answers) { a.LuksPassphrases = map[string]string{"vault": "b"} },
			want: []string{"the passphrase for LUKS device cryptroot is empty"},
		},
		{
			name: "passphrase with a newline",
			edit: func(a *Answers) { a.LuksPassphrases["vault"] = "b\n" },
			want: []string{"the passphrase for LUKS device vault must not contain a newline"},
		},
		{
			name: "empty passwords",
			edit: func(a *Answers) { a.RootPassword = ""; a.UserPassword = "" },
			want: []string{"the root password is empty", "the user password is empty"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := goodAnswers()
			tc.edit(&a)
			got := Validate(a, table())
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("Validate() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidateNeverQuotesASecret(t *testing.T) {
	a := goodAnswers()
	a.RootPassword = "hunter2-super-secret\n"
	a.LuksPassphrases["cryptroot"] = "topsecret-luks\n"
	for _, msg := range Validate(a, table()) {
		if strings.Contains(msg, "hunter2") || strings.Contains(msg, "topsecret") {
			t.Errorf("refusal message leaks a secret: %q", msg)
		}
	}
	if s := a.String(); strings.Contains(s, "hunter2") || strings.Contains(s, "topsecret") {
		t.Errorf("String() leaks a secret: %s", s)
	}
}

func TestWriteIsOwnerOnlyAndRoundTrips(t *testing.T) {
	path := filepath.Join(t.TempDir(), "answers.json")
	a := goodAnswers()
	if err := Write(path, a); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", info.Mode().Perm())
	}
	if InsecureMode(info.Mode()) {
		t.Error("InsecureMode(0600) = true")
	}
	back, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if back.RootPassword != "r" || back.LuksPassphrases["vault"] != "b" || back.Confirm != a.Confirm {
		t.Errorf("round trip lost data: %+v", back)
	}

	// A pre-existing world-readable file is tightened, not reused as is.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, a); err != nil {
		t.Fatal(err)
	}
	info, _ = os.Stat(path)
	if !InsecureMode(0o644) || InsecureMode(info.Mode()) {
		t.Errorf("Write left the file at %o", info.Mode().Perm())
	}
}
