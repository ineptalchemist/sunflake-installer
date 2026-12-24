package hosts

import (
	"strings"
	"testing"
)

const good = `{
  "privateInputs": ["buddybox", "ricebuddy", "codebuddy", "notebuddy", "rootbuddy"],
  "hosts": {
    "tower": {
      "diskoConfig": "modules/hosts/tower/_disko.nix",
      "hardwareConfig": "modules/hosts/tower/_hardware-configuration.nix",
      "generateHardwareConfig": true,
      "luksDevices": ["cryptroot", "vault"],
      "mountPoints": ["/mnt", "/mnt/boot", "/mnt/data", "/mnt/home", "/mnt/nix", "/mnt/agents"],
      "partitionLabels": ["sunflake-tower-esp", "sunflake-tower-cryptroot"],
      "passwords": "firstboot",
      "desktopHome": "user@tower-desktop"
    }
  }
}`

func TestParseAcceptsTheGeneratedTable(t *testing.T) {
	tab, err := Parse([]byte(good))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got, want := strings.Join(tab.PrivateInputs, ","), "buddybox,ricebuddy,codebuddy,notebuddy,rootbuddy"; got != want {
		t.Errorf("privateInputs = %q, want %q", got, want)
	}
	h, ok := tab.Host("tower")
	if !ok {
		t.Fatal("tower missing")
	}
	if !h.GenerateHardwareConfig || len(h.LuksDevices) != 2 || len(h.MountPoints) != 6 || len(h.PartitionLabels) != 2 || h.PartitionLabels[0] != "sunflake-tower-esp" || h.Passwords != PasswordsFirstboot || h.DesktopHome != "user@tower-desktop" {
		t.Errorf("tower decoded as %+v", h)
	}
	if err := h.Installable(); err != nil {
		t.Errorf("tower installable: %v", err)
	}
	if got := tab.Names(); len(got) != 1 || got[0] != "tower" {
		t.Errorf("Names() = %v", got)
	}
}

func TestValidateRejectsBrokenTables(t *testing.T) {
	tests := []struct {
		name  string
		table Table
		want  []string
	}{
		{
			name:  "no hosts",
			table: Table{PrivateInputs: []string{"buddybox"}},
			want:  []string{"no hosts"},
		},
		{
			name:  "no private inputs",
			table: Table{Hosts: map[string]*Host{"tower": {}}},
			want: []string{
				`host "tower": desktopHome "": must be a Home Manager configuration name`,
				`host "tower": diskoConfig "": must be a .nix path relative to the flake root`,
				`host "tower": hardwareConfig "": must be a .nix path relative to the flake root`,
				`host "tower": partitionLabels: empty`,
				`host "tower": passwords: empty`,
				"no privateInputs",
			},
		},
		{
			name: "private inputs",
			table: Table{
				PrivateInputs: []string{"ok", "bad name", "ok"},
				Hosts:         map[string]*Host{},
			},
			want: []string{
				"no hosts",
				`privateInputs "bad name": not a flake input name`,
				`privateInputs "ok": listed twice`,
			},
		},
		{
			name: "host fields",
			table: Table{
				PrivateInputs: []string{"buddybox"},
				Hosts: map[string]*Host{"tower": {
					DiskoConfig:     "/etc/passwd",
					HardwareConfig:  "hosts/../../etc/x.nix",
					LuksDevices:     []string{"a/b", "vault", "vault"},
					PartitionLabels: []string{"bad label", "dup", "dup"},
					Passwords:       "",
					DesktopHome:     "user@bad name",
				}},
			},
			want: []string{
				`host "tower": desktopHome "user@bad name": must be a Home Manager configuration name`,
				`host "tower": diskoConfig "/etc/passwd": must be a .nix path relative to the flake root`,
				`host "tower": hardwareConfig "hosts/../../etc/x.nix": must be a .nix path relative to the flake root`,
				`host "tower": luksDevices "a/b": use letters, digits, '-' and '_'`,
				`host "tower": luksDevices "vault": listed twice`,
				`host "tower": partitionLabels "bad label": use letters, digits, '.', '_' and '-'`,
				`host "tower": partitionLabels "dup": listed twice`,
				`host "tower": passwords: empty`,
			},
		},
		{
			name: "empty luks list",
			table: Table{
				PrivateInputs: []string{"buddybox"},
				Hosts:         map[string]*Host{"tower": {LuksDevices: nil}},
			},
			want: []string{
				`host "tower": desktopHome "": must be a Home Manager configuration name`,
				`host "tower": diskoConfig "": must be a .nix path relative to the flake root`,
				`host "tower": hardwareConfig "": must be a .nix path relative to the flake root`,
				`host "tower": partitionLabels: empty`,
				`host "tower": passwords: empty`,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.table.Validate()
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("Validate() =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

func TestParseAcceptsAnUnencryptedHost(t *testing.T) {
	const plain = `{
  "privateInputs": ["buddybox"],
  "hosts": {
    "plain": {
      "diskoConfig": "modules/hosts/plain/_disko.nix",
      "hardwareConfig": "modules/hosts/plain/_hardware-configuration.nix",
      "generateHardwareConfig": true,
      "luksDevices": [],
      "mountPoints": ["/mnt", "/mnt/boot", "/mnt/nix", "/mnt/home", "/mnt/agents"],
      "partitionLabels": ["sunflake-plain-esp", "sunflake-plain-root"],
      "passwords": "firstboot",
      "desktopHome": "user@plain-desktop"
    }
  }
}`
	tab, err := Parse([]byte(plain))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	h, ok := tab.Host("plain")
	if !ok {
		t.Fatal("plain missing")
	}
	if len(h.LuksDevices) != 0 {
		t.Errorf("luksDevices = %v, want empty", h.LuksDevices)
	}
	if len(h.MountPoints) != 5 {
		t.Errorf("mountPoints = %v, want 5 entries", h.MountPoints)
	}
	for _, mp := range h.MountPoints {
		if mp == "/mnt/data" {
			t.Errorf("unencrypted host has /mnt/data: %v", h.MountPoints)
		}
	}
	if err := h.Installable(); err != nil {
		t.Errorf("plain not installable: %v", err)
	}
}

func TestValidateRejectsBadMountPoints(t *testing.T) {
	h := &Host{
		DiskoConfig:     "d.nix",
		HardwareConfig:  "h.nix",
		MountPoints:     []string{"/mnt", "/mnt/../etc", "/home", "/mnt/a b"},
		PartitionLabels: []string{"sunflake-tower-esp"},
		Passwords:       "firstboot",
		DesktopHome:     "user@tower-desktop",
	}
	want := []string{
		`host "tower": mountPoints "/home": must be a path under /mnt`,
		`host "tower": mountPoints "/mnt/../etc": not a plain path`,
		`host "tower": mountPoints "/mnt/a b": not a plain path`,
	}
	got := (&Table{PrivateInputs: []string{"buddybox"}, Hosts: map[string]*Host{"tower": h}}).Validate()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Validate() =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestValidateRejectsLongPartitionLabels(t *testing.T) {
	long := strings.Repeat("a", 37)
	h := &Host{
		DiskoConfig:     "d.nix",
		HardwareConfig:  "h.nix",
		PartitionLabels: []string{long},
		Passwords:       "firstboot",
		DesktopHome:     "user@tower-desktop",
	}
	got := (&Table{PrivateInputs: []string{"buddybox"}, Hosts: map[string]*Host{"tower": h}}).Validate()
	want := []string{`host "tower": partitionLabels "` + long + `": longer than 36 characters (GPT limit)`}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Validate() = %q, want %q", got, want)
	}
}

func TestParseRefusesAnInvalidTable(t *testing.T) {
	for _, in := range []string{`{`, `{"hosts": {}}`, `{"privateInputs": [], "hosts": {}}`} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("Parse(%s) succeeded, want an error", in)
		}
	}
}

func TestInstallableRefusesUnknownPasswordModes(t *testing.T) {
	tests := []struct {
		passwords string
		wantErr   string
	}{
		{passwords: "firstboot", wantErr: ""},
		{passwords: "sops", wantErr: `host uses passwords = "sops"; this installer only implements "firstboot"`},
		{passwords: "", wantErr: `host uses passwords = ""; this installer only implements "firstboot"`},
	}
	for _, tc := range tests {
		err := (&Host{Passwords: tc.passwords}).Installable()
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("passwords %q: %v", tc.passwords, err)
		case tc.wantErr != "" && (err == nil || err.Error() != tc.wantErr):
			t.Errorf("passwords %q: got %v, want %q", tc.passwords, err, tc.wantErr)
		}
	}
}
