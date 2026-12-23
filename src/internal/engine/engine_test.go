package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sunflake/installer/internal/answers"
	"sunflake/installer/internal/hosts"
	"sunflake/installer/internal/lsblk"
)

func testTable() *hosts.Table {
	return &hosts.Table{
		PrivateInputs: []string{"buddybox", "ricebuddy"},
		Hosts: map[string]*hosts.Host{"tower": {
			DiskoConfig:            "modules/hosts/tower/_disko.nix",
			HardwareConfig:         "modules/hosts/tower/_hardware-configuration.nix",
			GenerateHardwareConfig: true,
			LuksDevices:            []string{"cryptroot", "vault"},
			MountPoints:            []string{"/mnt", "/mnt/boot", "/mnt/nix", "/mnt/home", "/mnt/agents", "/mnt/data"},
			PartitionLabels:        []string{"sunflake-tower-esp", "sunflake-tower-cryptroot"},
			Passwords:              "firstboot",
			DesktopHome:            "user@tower-desktop",
		}},
	}
}

func testPaths(dir string) Paths {
	p := DefaultPaths()
	p.StateDir = filepath.Join(dir, "run", "sunflake")
	p.LogFile = p.StateDir + "/install.log"
	p.FlakeDir = p.StateDir + "/flake"
	p.DiskNix = p.StateDir + "/disk.nix"
	p.DoneFile = p.StateDir + "/done"
	p.IsoRoot = filepath.Join(dir, "iso", "sunflake")
	p.IsoRepos = filepath.Join(dir, "iso", "repos")
	p.WrapperPath = filepath.Join(dir, "iso", "installer", "disko-wrapper.nix")
	p.Target = filepath.Join(dir, "mnt")
	p.PasswordsDir = p.Target + "/var/lib/sunflake"
	p.PasswordsFile = p.PasswordsDir + "/initial-passwords"
	p.HomeMarker = p.PasswordsDir + "/home-activation"
	p.RepoTarget = p.Target + "/home/user/Projects/sunflake"
	p.ProfilesLink = p.Target + "/nix/var/nix/profiles/system"
	return p
}

const testHomeGeneration = "/nix/store/test-home-manager-generation"

func testAnswers() answers.Answers {
	return answers.Answers{
		Host:            "tower",
		Disk:            "/dev/nvme0n1",
		Confirm:         "WIPE /dev/nvme0n1",
		LuksPassphrases: map[string]string{"cryptroot": "luks-root-secret", "vault": "luks-vault-secret"},
		RootPassword:    "root-password-secret",
		UserPassword:    "user-password-secret",
	}
}

func testProbe() DiskProbe {
	return DiskProbe{
		Disks: []lsblk.Disk{
			{Name: "nvme0n1", Size: 500 << 30, Type: "disk", Tran: "nvme"},
			{Name: "sda", Size: 1 << 30, Type: "disk", Tran: "usb"},
		},
		Resolved:      "nvme0n1",
		Size:          500 << 30,
		InstallerDisk: "sr0",
	}
}

// fakeRunner records every command and what was piped to it, and answers
// from scripts instead of running anything.
type fakeRunner struct {
	calls   []call
	outputs map[string]string // keyed by argv[0]
	byArgv  map[string]string // keyed by the joined argv; wins over outputs
	fail    map[string]error  // keyed by argv[0]
}

type call struct {
	argv  []string
	stdin string
}

func (f *fakeRunner) Run(_ context.Context, argv []string, stdin io.Reader, stdout io.Writer) error {
	c := call{argv: append([]string(nil), argv...)}
	if stdin != nil {
		b, _ := io.ReadAll(stdin)
		c.stdin = string(b)
	}
	f.calls = append(f.calls, c)
	if err := f.fail[argv[0]]; err != nil {
		return err
	}
	out, ok := f.byArgv[strings.Join(argv, " ")]
	if !ok {
		out = f.outputs[argv[0]]
	}
	if stdout != nil && out != "" {
		io.WriteString(stdout, out)
	}
	return nil
}

func (f *fakeRunner) Output(ctx context.Context, argv ...string) ([]byte, error) {
	var b strings.Builder
	if err := f.Run(ctx, argv, nil, &b); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

func (f *fakeRunner) argvs() []string {
	var out []string
	for _, c := range f.calls {
		out = append(out, strings.Join(c.argv, " "))
	}
	return out
}

func TestNixString(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: `/dev/nvme0n1`, want: `"/dev/nvme0n1"`},
		{in: `a"b`, want: `"a\"b"`},
		{in: `a\b`, want: `"a\\b"`},
		{in: "a\nb\tc\rd", want: `"a\nb\tc\rd"`},
		{in: `$HOME`, want: `"$HOME"`},
		{in: `${thing}`, wantErr: true},
		{in: "a\x00b", wantErr: true},
	}
	for _, tc := range tests {
		got, err := NixString(tc.in)
		switch {
		case tc.wantErr && err == nil:
			t.Errorf("NixString(%q) = %q, want an error", tc.in, got)
		case !tc.wantErr && (err != nil || got != tc.want):
			t.Errorf("NixString(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
}

func TestDiskWrapper(t *testing.T) {
	got, err := DiskWrapper(DefaultPaths().WrapperPath, "/dev/nvme0n1", "modules/hosts/tower/_disko.nix")
	if err != nil {
		t.Fatal(err)
	}
	want := `import /iso/installer/disko-wrapper.nix { device = "/dev/nvme0n1"; hostDisko = /iso/sunflake/modules/hosts/tower/_disko.nix; }` + "\n"
	if got != want {
		t.Errorf("wrapper =\n%s\nwant\n%s", got, want)
	}
	for _, device := range []string{`/dev/nvme0n1"; hostDisko = /etc/passwd; } #`, "/dev/a b", "/dev/${x}", "nvme0n1", "/dev/.."} {
		if _, err := DiskWrapper(DefaultPaths().WrapperPath, device, "d.nix"); err == nil {
			t.Errorf("DiskWrapper accepted device %q", device)
		}
	}
	if _, err := DiskWrapper(DefaultPaths().WrapperPath, "/dev/sda", "../x.nix"); err == nil {
		t.Error("DiskWrapper accepted a diskoConfig outside the flake")
	}
}

// Inspect reads the mounts out of the same listing the disk screen gets, so
// a mounted partition, a mapping inside one, and swap all count.
func TestInspectReadsMountsFromTheListing(t *testing.T) {
	label := filepath.Join(t.TempDir(), "sunflake-installer")
	if err := os.WriteFile(label, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r := &fakeRunner{byArgv: map[string]string{
		"lsblk -dbno SIZE /dev/nvme0n1": "500107862016\n",
		"lsblk -no PKNAME " + label:     "\n",
	}, outputs: map[string]string{"lsblk": `{"blockdevices":[
	 {"name":"nvme0n1","size":500107862016,"type":"disk","mountpoints":[null],"children":[
	   {"name":"nvme0n1p1","size":1073741824,"type":"part","mountpoints":["/boot"]},
	   {"name":"nvme0n1p2","size":884763262976,"type":"part","children":[
	     {"name":"cryptroot","type":"crypt","mountpoints":["/","/nix"]}]}]},
	 {"name":"sdb","size":1024,"type":"disk","mountpoints":["[SWAP]"]}
	]}`}, fail: map[string]error{}}
	p, err := Inspect(context.Background(), r, label, "/dev/nvme0n1")
	if err != nil {
		t.Fatal(err)
	}
	if p.Resolved != "nvme0n1" || p.Size != 500107862016 {
		t.Errorf("probe = %+v", p)
	}
	if got := strings.Join(p.Mounts, ","); got != "/boot,/,/nix" {
		t.Errorf("mounts = %q", got)
	}
}

func TestInstallableDisks(t *testing.T) {
	disks := []lsblk.Disk{
		{Name: "nvme0n1", Type: "disk", Tran: "nvme"},
		{Name: "sda", Type: "disk", Tran: "usb"},
		{Name: "sdb", Type: "disk", Tran: "sata"},
		{Name: "sr0", Type: "rom", Tran: "sata"},
		{Name: "loop0", Type: "loop"},
	}
	got := InstallableDisks(disks, "sdb")
	if len(got) != 1 || got[0].Name != "nvme0n1" {
		t.Errorf("InstallableDisks = %+v, want only nvme0n1", got)
	}
	if got := InstallableDisks(disks, ""); len(got) != 2 {
		t.Errorf("InstallableDisks without an installer disk = %+v", got)
	}
}

func TestCheckDisk(t *testing.T) {
	tests := []struct {
		name string
		edit func(*answers.Answers, *DiskProbe, *bool, *bool)
		want []string
	}{
		{name: "acceptable", edit: func(*answers.Answers, *DiskProbe, *bool, *bool) {}},
		{
			name: "injection in the path",
			edit: func(a *answers.Answers, _ *DiskProbe, _ *bool, _ *bool) { a.Disk = "/dev/x\"; } #" },
			want: []string{`disk "/dev/x\"; } #" is not a plain /dev/ path`},
		},
		{
			name: "not a whole disk",
			edit: func(_ *answers.Answers, _ *DiskProbe, dev *bool, sys *bool) { *dev, *sys = false, false },
			want: []string{`disk "/dev/nvme0n1" is not a whole-disk device`},
		},
		{
			name: "a partition",
			edit: func(a *answers.Answers, p *DiskProbe, _ *bool, sys *bool) {
				a.Disk, a.Confirm = "/dev/nvme0n1p2", "WIPE /dev/nvme0n1p2"
				p.Resolved = "nvme0n1p2"
				*sys = false
			},
			want: []string{
				`disk "/dev/nvme0n1p2" is not a whole-disk device`,
				`lsblk does not list /dev/nvme0n1p2 as a disk`,
			},
		},
		{
			name: "the installer's own disk",
			edit: func(_ *answers.Answers, p *DiskProbe, _ *bool, _ *bool) { p.InstallerDisk = "nvme0n1" },
			want: []string{`disk "/dev/nvme0n1" is the one the installer is running from`},
		},
		{
			name: "mounted",
			edit: func(_ *answers.Answers, p *DiskProbe, _ *bool, _ *bool) { p.Mounts = []string{"/boot", "/"} },
			want: []string{`disk "/dev/nvme0n1" has mounted partitions (/boot, /); unmount them or choose another disk`},
		},
		{
			name: "swap counts as mounted",
			edit: func(_ *answers.Answers, p *DiskProbe, _ *bool, _ *bool) { p.Mounts = []string{"[SWAP]"} },
			want: []string{`disk "/dev/nvme0n1" has mounted partitions ([SWAP]); unmount them or choose another disk`},
		},
		{
			name: "colliding partition label on another disk",
			edit: func(_ *answers.Answers, p *DiskProbe, _ *bool, _ *bool) {
				p.Disks = append(p.Disks, lsblk.Disk{
					Name: "sdb", Type: "disk", Serial: "OTHER",
					Children: []lsblk.Child{{Name: "sdb1", Type: "part", PartLabel: "sunflake-tower-esp"}},
				})
			},
			want: []string{`partition label "sunflake-tower-esp" already exists on /dev/sdb, another attached disk; relabel or detach that disk before installing`},
		},
		{
			name: "the target's own old label is allowed on reinstall",
			edit: func(_ *answers.Answers, p *DiskProbe, _ *bool, _ *bool) {
				p.Disks[0].Children = []lsblk.Child{{Name: "nvme0n1p1", Type: "part", PartLabel: "sunflake-tower-esp"}}
			},
		},
		{
			name: "confirm mismatch",
			edit: func(a *answers.Answers, _ *DiskProbe, _ *bool, _ *bool) { a.Confirm = "WIPE /dev/nvme0n2" },
			want: []string{`confirm is not exactly "WIPE /dev/nvme0n1"`},
		},
		{
			name: "too small",
			edit: func(_ *answers.Answers, p *DiskProbe, _ *bool, _ *bool) { p.Size = 149<<30 + 1<<29 },
			want: []string{`disk "/dev/nvme0n1" is 149.5 GiB; the layout needs at least 150.0 GiB`},
		},
		{
			name: "exactly the minimum",
			edit: func(_ *answers.Answers, p *DiskProbe, _ *bool, _ *bool) { p.Size = MinDiskBytes },
		},
		{
			name: "an optical device",
			edit: func(_ *answers.Answers, p *DiskProbe, _ *bool, _ *bool) {
				p.Resolved, p.InstallerDisk = "sr0", ""
				p.Disks = []lsblk.Disk{{Name: "sr0", Type: "rom"}}
			},
			want: []string{`/dev/sr0 is a rom device, not a disk`},
		},
	}
	host, _ := testTable().Host("tower")
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a, p := testAnswers(), testProbe()
			dev, sys := true, true
			tc.edit(&a, &p, &dev, &sys)
			got := CheckDisk(a, host, p, dev, sys)
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("CheckDisk = %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestCheckEnvironment(t *testing.T) {
	host, _ := testTable().Host("tower")
	ok := Environment{UEFI: true, Flake: true, DiskoConfig: true}
	if errs := CheckEnvironment(ok, host); len(errs) != 0 {
		t.Errorf("a complete environment refused: %q", errs)
	}
	bad := Environment{MissingInputs: []string{"buddybox", "ricebuddy"}}
	errs := CheckEnvironment(bad, host)
	want := []string{
		"the machine did not boot in UEFI mode (/sys/firmware/efi is missing); switch the firmware to UEFI boot",
		"/iso/sunflake/flake.nix is missing: this is not the sunflake installer medium",
		"the host's disk layout modules/hosts/tower/_disko.nix is missing from the installer medium",
		`private input "buddybox" has no source at /iso/repos/buddybox`,
		`private input "ricebuddy" has no source at /iso/repos/ricebuddy`,
	}
	if strings.Join(errs, "\n") != strings.Join(want, "\n") {
		t.Errorf("CheckEnvironment =\n%s\nwant\n%s", strings.Join(errs, "\n"), strings.Join(want, "\n"))
	}
}

func TestDryRunHasNoSecrets(t *testing.T) {
	a, host, p := testAnswers(), testTable().Hosts["tower"], testPaths("/x")
	out := Render(Plan(a, host, testTable(), p), NetResult{OK: true, Detail: "HTTP 200"}, true)
	for _, secret := range []string{"luks-root-secret", "luks-vault-secret", "root-password-secret", "user-password-secret"} {
		if strings.Contains(out, secret) {
			t.Errorf("dry-run output contains the secret %q:\n%s", secret, out)
		}
	}
	for _, want := range []string{
		"[1/10] Network", "[2/10] Working copy", "[3/10] Secrets", "[4/10] Evaluate", "[5/10] Partition",
		"[6/10] Install", "[7/10] Passwords", "[8/10] Repository", "[9/10] Home environment", "[10/10] Verify",
		"nixos-generate-config --show-hardware-config --no-filesystems",
		"disko --dry-run --mode destroy,format,mount --yes-wipe-all-disks " + p.DiskNix,
		"disko --mode destroy,format,mount --yes-wipe-all-disks " + p.DiskNix,
		"mountpoint -q /mnt/data",
		"nixos-install --root " + p.Target + " --flake " + p.FlakeDir + "#tower --no-write-lock-file --no-channel-copy --no-root-passwd" +
			" --override-input buddybox path:" + p.IsoRepos + "/buddybox --override-input ricebuddy path:" + p.IsoRepos + "/ricebuddy",
		"openssl passwd -6 -stdin   # stdin: <redacted>",
		"chown -R 1001:100 " + p.RepoTarget,
		`write ` + p.DiskNix + `: import ` + p.WrapperPath + ` { device = "/dev/nvme0n1"; hostDisko = /iso/sunflake/modules/hosts/tower/_disko.nix; }`,
		`nix build --store ` + p.Target + ` --extra-substituters auto?trusted=1 --option http-connections 4 --no-write-lock-file --out-link ` +
			p.Target + `/nix/var/nix/gcroots/sunflake-home-activation --print-out-paths ` +
			p.FlakeDir + `#homeConfigurations."user@tower-desktop".activationPackage --override-input buddybox path:` +
			p.IsoRepos + `/buddybox --override-input ricebuddy path:` + p.IsoRepos + `/ricebuddy`,
		"stage " + p.HomeMarker + " with the generation path",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "--system") {
		t.Error("dry-run passes --system to nixos-install")
	}
	if got := PassFile(p.StateDir, "vault"); got != p.StateDir+"/luks-vault.pass" {
		t.Errorf("PassFile = %q", got)
	}
}

func TestPlanUsesTheHostTablesDesktopHome(t *testing.T) {
	table := testTable()
	host := *table.Hosts["tower"]
	host.DesktopHome = "user@custom-desktop-profile"
	table.Hosts["tower"] = &host
	p := testPaths("/x")
	out := Render(Plan(testAnswers(), &host, table, p), NetResult{OK: true, Detail: "HTTP 200"}, true)
	if !strings.Contains(out, `#homeConfigurations."user@custom-desktop-profile".activationPackage`) {
		t.Errorf("the plan does not build the host table's desktopHome:\n%s", out)
	}
	if strings.Contains(out, `#homeConfigurations."user@tower".activationPackage`) {
		t.Errorf("the plan derived the full user@host profile instead of using desktopHome:\n%s", out)
	}
}

// fixture builds the installer medium and the target the fake install needs.
func fixture(t *testing.T) (Paths, *fakeRunner) {
	t.Helper()
	dir := t.TempDir()
	p := testPaths(dir)
	for _, path := range []string{
		p.IsoRoot + "/flake.nix",
		p.IsoRoot + "/modules/hosts/tower/_disko.nix",
		p.WrapperPath,
		p.IsoRepos + "/buddybox",
		p.IsoRepos + "/ricebuddy",
	} {
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte("# fixture\n"), 0o444)
	}
	r := &fakeRunner{
		outputs: map[string]string{
			"nixos-generate-config": "# hardware\n",
			"openssl":               "$6$rounds=4096$salt$hash\n",
			"nix":                   testHomeGeneration + "\n",
		},
		fail: map[string]error{},
	}
	os.MkdirAll(p.Target+testHomeGeneration, 0o755)
	os.WriteFile(p.Target+testHomeGeneration+"/activate", []byte("#!/bin/sh\n"), 0o755)
	return p, r
}

func runOptions(t *testing.T, p Paths, r *fakeRunner, dry bool) Options {
	t.Helper()
	ans := filepath.Join(t.TempDir(), "answers.json")
	if err := answers.Write(ans, testAnswers()); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	return Options{
		AnswersPath: ans,
		DryRun:      dry,
		Table:       testTable(),
		Paths:       p,
		Stdout:      &out,
		Runner:      r,
		Inspect: func(context.Context, string) (DiskProbe, error) {
			return testProbe(), nil
		},
		ProbeNetwork: func(context.Context) NetResult { return NetResult{OK: true, Detail: "HTTP 200", Took: time.Second} },
		// The Exists and WholeDisk hooks stand in for /sys/firmware/efi,
		// /dev and /sys/block, which a test machine may not have the
		// installer's shape of; the fixture has the rest.
		Exists:    func(string) bool { return true },
		WholeDisk: func(string) (bool, bool) { return true, true },
	}
}

func TestRunRefusesWhenAPlannedPartitionLabelExistsOnAnotherDisk(t *testing.T) {
	p, r := fixture(t)
	opts := runOptions(t, p, r, true)
	opts.Inspect = func(context.Context, string) (DiskProbe, error) {
		probe := testProbe()
		probe.Disks = append(probe.Disks, lsblk.Disk{
			Name: "sdb", Type: "disk", Serial: "OTHER",
			Children: []lsblk.Child{{Name: "sdb1", Type: "part", PartLabel: "sunflake-tower-esp"}},
		})
		return probe, nil
	}
	err := Run(context.Background(), opts)
	var refused *RefusedError
	if !errors.As(err, &refused) || ExitCode(err) != 2 {
		t.Fatalf("Run = %v, want a pre-flight refusal", err)
	}
	if len(refused.Reasons) != 1 || !strings.Contains(refused.Reasons[0], `partition label "sunflake-tower-esp" already exists on /dev/sdb`) {
		t.Errorf("refusal reasons = %q", refused.Reasons)
	}
	if len(r.calls) != 0 {
		t.Errorf("a refused run executed %v", r.argvs())
	}
}

func TestRunRefusesWithoutTheInstallerMedium(t *testing.T) {
	p, r := fixture(t)
	opts := runOptions(t, p, r, true)
	opts.Exists = func(string) bool { return false }
	err := Run(context.Background(), opts)
	var refused *RefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("Run = %v, want a refusal", err)
	}
	if ExitCode(err) != 2 {
		t.Errorf("ExitCode = %d, want 2", ExitCode(err))
	}
	if len(r.calls) != 0 {
		t.Errorf("a refused run executed %v", r.argvs())
	}
}

func TestRunDefaultsTheExistenceHook(t *testing.T) {
	// A real install passes no hooks: Run has to default them itself.
	// A nil Exists used to reach lookEnvironment and panic there, so every
	// real run -- dry or not -- crashed before the pre-flight had judged
	// anything.
	p, r := fixture(t)
	opts := runOptions(t, p, r, true)
	opts.Exists = nil
	opts.WholeDisk = nil
	opts.Inspect = nil
	// Not a /dev/ path, so the pre-flight stops before it would run lsblk.
	a := testAnswers()
	a.Disk = "nvme0n1"
	a.Confirm = answers.ExpectedConfirm(a.Disk)
	opts.AnswersPath = filepath.Join(t.TempDir(), "answers.json")
	if err := answers.Write(opts.AnswersPath, a); err != nil {
		t.Fatal(err)
	}
	err := Run(context.Background(), opts)
	var refused *RefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("Run = %v, want a refusal", err)
	}
	if len(r.calls) != 0 {
		t.Errorf("a refused run executed %v", r.argvs())
	}
}

func TestRunDryRunTouchesOnlyTheStateDir(t *testing.T) {
	p, r := fixture(t)
	opts := runOptions(t, p, r, true)
	opts.Exists = func(path string) bool { return true }
	err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.calls) != 0 {
		t.Errorf("a dry run executed %v", r.argvs())
	}
	for _, path := range []string{p.DiskNix, p.FlakeDir, p.DoneFile, p.StateDir + "/luks-cryptroot.pass", p.PasswordsFile, p.RepoTarget} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("dry run created %s", path)
		}
	}
	if _, err := os.Stat(p.LogFile); err != nil {
		t.Errorf("the dry run did not write its log: %v", err)
	}
	info, _ := os.Stat(p.StateDir)
	if info.Mode().Perm() != 0o700 {
		t.Errorf("state dir mode = %o", info.Mode().Perm())
	}
	log, _ := os.ReadFile(p.LogFile)
	for _, secret := range []string{"luks-root-secret", "root-password-secret"} {
		if strings.Contains(string(log), secret) {
			t.Error("the log contains a secret")
		}
	}
}

func TestRunRefusesWhenTheNetworkIsDown(t *testing.T) {
	p, r := fixture(t)
	opts := runOptions(t, p, r, false)
	opts.Exists = func(string) bool { return true }
	opts.ProbeNetwork = func(context.Context) NetResult { return NetResult{Detail: "dial tcp: no route to host"} }
	err := Run(context.Background(), opts)
	var refused *RefusedError
	if !errors.As(err, &refused) || !strings.Contains(strings.Join(refused.Reasons, " "), NetworkHelp) {
		t.Fatalf("Run = %v, want a refusal that says how to connect", err)
	}
	if len(r.calls) != 0 {
		t.Errorf("a refused run executed %v", r.argvs())
	}
}

func TestRunInstallsWithTheRunbooksCommands(t *testing.T) {
	p, r := fixture(t)
	opts := runOptions(t, p, r, false)
	opts.Exists = func(string) bool { return true }
	os.MkdirAll(filepath.Dir(p.ProfilesLink), 0o755)
	os.MkdirAll(p.ProfilesLink, 0o755)
	if err := Run(context.Background(), opts); err != nil {
		t.Fatalf("Run: %v", err)
	}

	want := []string{
		"nixos-generate-config --show-hardware-config --no-filesystems",
		"disko --dry-run --mode destroy,format,mount --yes-wipe-all-disks " + p.DiskNix,
		"disko --mode destroy,format,mount --yes-wipe-all-disks " + p.DiskNix,
		"mountpoint -q /mnt", "mountpoint -q /mnt/boot", "mountpoint -q /mnt/nix",
		"mountpoint -q /mnt/home", "mountpoint -q /mnt/agents", "mountpoint -q /mnt/data",
		"chmod 0755 /mnt", "chmod 0755 /mnt/boot", "chmod 0755 /mnt/nix", "chmod 0755 /mnt/home", "chmod 0755 /mnt/agents", "chmod 0755 /mnt/data",
		"nixos-install --root " + p.Target + " --flake " + p.FlakeDir + "#tower --no-write-lock-file --no-channel-copy --no-root-passwd" +
			" --override-input buddybox path:" + p.IsoRepos + "/buddybox --override-input ricebuddy path:" + p.IsoRepos + "/ricebuddy",
		"disko --mode mount " + p.DiskNix,
		"mountpoint -q /mnt", "mountpoint -q /mnt/boot", "mountpoint -q /mnt/nix",
		"mountpoint -q /mnt/home", "mountpoint -q /mnt/agents", "mountpoint -q /mnt/data",
		"chmod 0755 /mnt", "chmod 0755 /mnt/boot", "chmod 0755 /mnt/nix", "chmod 0755 /mnt/home", "chmod 0755 /mnt/agents", "chmod 0755 /mnt/data",
		"openssl passwd -6 -stdin", "openssl passwd -6 -stdin",
		"chown -R 1001:100 " + p.RepoTarget,
		`nix build --store ` + p.Target + ` --extra-substituters auto?trusted=1 --option http-connections 4 --no-write-lock-file --out-link ` +
			p.Target + `/nix/var/nix/gcroots/sunflake-home-activation --print-out-paths ` +
			p.FlakeDir + `#homeConfigurations."user@tower-desktop".activationPackage --override-input buddybox path:` +
			p.IsoRepos + `/buddybox --override-input ricebuddy path:` + p.IsoRepos + `/ricebuddy`,
	}
	if got := r.argvs(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("commands =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Secrets travelled on stdin only, to openssl, and in order.
	var stdins []string
	for _, c := range r.calls {
		if strings.Contains(strings.Join(c.argv, " "), "secret") {
			t.Errorf("a secret is in argv: %v", c.argv)
		}
		if c.stdin != "" {
			stdins = append(stdins, c.stdin)
		}
	}
	if strings.Join(stdins, "|") != "root-password-secret\n|user-password-secret\n" {
		t.Errorf("stdin payloads = %q", stdins)
	}

	// The passphrases are in 0600 files without a newline; nothing else has them.
	for name, secret := range testAnswers().LuksPassphrases {
		b, err := os.ReadFile(p.StateDir + "/luks-" + name + ".pass")
		if err != nil || string(b) != secret {
			t.Errorf("pass file %s = %q, %v", name, b, err)
		}
		info, _ := os.Stat(p.StateDir + "/luks-" + name + ".pass")
		if info.Mode().Perm() != 0o600 {
			t.Errorf("pass file %s mode = %o", name, info.Mode().Perm())
		}
	}
	pw, _ := os.ReadFile(p.PasswordsFile)
	if !strings.HasPrefix(string(pw), "root:$6$rounds=4096$salt$hash\nuser:$6$") {
		t.Errorf("password file = %q", pw)
	}
	info, _ := os.Stat(p.PasswordsFile)
	dir, _ := os.Stat(p.PasswordsDir)
	if info.Mode().Perm() != 0o600 || dir.Mode().Perm() != 0o700 {
		t.Errorf("password file/dir modes = %o / %o", info.Mode().Perm(), dir.Mode().Perm())
	}
	marker, _ := os.ReadFile(p.HomeMarker)
	if string(marker) != testHomeGeneration+"\n" {
		t.Errorf("home activation marker = %q", marker)
	}
	markerInfo, _ := os.Stat(p.HomeMarker)
	if markerInfo == nil || markerInfo.Mode().Perm() != 0o600 {
		t.Errorf("home activation marker mode = %v", markerInfo)
	}

	// The working copy got the generated hardware config; the medium did not.
	hw, _ := os.ReadFile(p.FlakeDir + "/modules/hosts/tower/_hardware-configuration.nix")
	if string(hw) != "# hardware\n" {
		t.Errorf("hardware config = %q", hw)
	}
	iso, _ := os.ReadFile(p.IsoRoot + "/flake.nix")
	if string(iso) != "# fixture\n" {
		t.Errorf("the medium was modified: %q", iso)
	}
	flakeInfo, _ := os.Stat(p.FlakeDir + "/flake.nix")
	if flakeInfo.Mode().Perm()&0o200 == 0 {
		t.Errorf("the working copy is not writable: %o", flakeInfo.Mode().Perm())
	}
	repo, _ := os.Stat(p.RepoTarget + "/flake.nix")
	if repo == nil || repo.Mode().Perm()&0o200 == 0 {
		t.Errorf("the repository copy is missing or not writable: %v", repo)
	}
	if _, err := os.Stat(p.DoneFile); err != nil {
		t.Errorf("done file: %v", err)
	}
	diskNix, _ := os.ReadFile(p.DiskNix)
	if !strings.HasPrefix(string(diskNix), "import "+p.WrapperPath+" { device = \"/dev/nvme0n1\"; hostDisko = /iso/sunflake/") {
		t.Errorf("disk.nix = %q", diskNix)
	}
	log, _ := os.ReadFile(p.LogFile)
	for _, secret := range []string{"luks-root-secret", "luks-vault-secret", "root-password-secret", "user-password-secret"} {
		if strings.Contains(string(log), secret) {
			t.Error("the log contains a secret")
		}
	}
}

// The events are the TUI's whole view of a run: each step starts, then
// finishes in order, and nothing is reported after a failure.
func TestRunReportsEachStepInOrder(t *testing.T) {
	p, r := fixture(t)
	opts := runOptions(t, p, r, false)
	opts.Exists = func(string) bool { return true }
	os.MkdirAll(filepath.Dir(p.ProfilesLink), 0o755)
	os.MkdirAll(p.ProfilesLink, 0o755)
	var events []Event
	opts.Progress = func(e Event) {
		if e.Total != 10 || e.Title == "" {
			t.Errorf("event %+v is missing its total or title", e)
		}
		events = append(events, e)
	}
	if err := Run(context.Background(), opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var got []string
	for _, e := range events {
		got = append(got, fmt.Sprintf("%d %s", e.Index, e.Kind))
	}
	var want []string
	for i, name := range []string{stepNetwork, stepWorkingCopy, stepSecrets, stepEvaluate, stepPartition, stepInstall, stepPasswords, stepRepository, stepHome, stepVerify} {
		if events[2*i].Title != name {
			t.Errorf("step %d is %q, want %q", i, events[2*i].Title, name)
		}
		want = append(want, fmt.Sprintf("%d start", i), fmt.Sprintf("%d done", i))
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("events =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestRunReportsAFailedStep(t *testing.T) {
	p, r := fixture(t)
	r.fail["disko"] = fmt.Errorf("exit status 1")
	opts := runOptions(t, p, r, false)
	opts.Exists = func(string) bool { return true }
	var events []Event
	opts.Progress = func(e Event) { events = append(events, e) }
	if err := Run(context.Background(), opts); err == nil {
		t.Fatal("Run succeeded although disko failed")
	}
	last := events[len(events)-1]
	if last.Kind != EventFail || last.Title != stepEvaluate || last.Err == nil || !strings.Contains(last.Err.Error(), "exit status 1") {
		t.Errorf("last event = %+v, want a failure of %s carrying disko's error", last, stepEvaluate)
	}
	for _, e := range events[:len(events)-1] {
		if e.Kind == EventFail {
			t.Errorf("an earlier event failed: %+v", e)
		}
	}
	if len(events) != 2*3+2 { // three steps started and done, then Evaluate started and failed
		t.Errorf("got %d events, want 8: %+v", len(events), events)
	}
}

func TestRunWithoutProgress(t *testing.T) {
	p, r := fixture(t)
	opts := runOptions(t, p, r, false)
	opts.Exists = func(string) bool { return true }
	opts.Progress = nil
	os.MkdirAll(filepath.Dir(p.ProfilesLink), 0o755)
	os.MkdirAll(p.ProfilesLink, 0o755)
	if err := Run(context.Background(), opts); err != nil {
		t.Fatalf("Run with a nil Progress: %v", err)
	}
}

func TestRunWithAnUnencryptedHostMountsOnlyItsOwnPoints(t *testing.T) {
	p, r := fixture(t)
	table := testTable()
	host := *table.Hosts["tower"]
	host.LuksDevices = nil
	host.MountPoints = []string{"/mnt", "/mnt/boot", "/mnt/nix", "/mnt/home", "/mnt/agents"}
	table.Hosts = map[string]*hosts.Host{"tower": &host}

	opts := runOptions(t, p, r, false)
	opts.Table = table
	opts.Exists = func(string) bool { return true }
	opts.AnswersPath = filepath.Join(t.TempDir(), "answers.json")
	a := testAnswers()
	a.LuksPassphrases = nil
	if err := answers.Write(opts.AnswersPath, a); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(p.ProfilesLink), 0o755)
	os.MkdirAll(p.ProfilesLink, 0o755)
	if err := Run(context.Background(), opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, argv := range r.argvs() {
		if strings.Contains(argv, "/mnt/data") || strings.Contains(argv, "luks") {
			t.Errorf("unencrypted run touched LUKS or /mnt/data: %s", argv)
		}
	}
	for _, want := range []string{
		"mountpoint -q /mnt", "mountpoint -q /mnt/boot", "mountpoint -q /mnt/nix", "mountpoint -q /mnt/home", "mountpoint -q /mnt/agents",
		"chmod 0755 /mnt", "chmod 0755 /mnt/boot", "chmod 0755 /mnt/nix", "chmod 0755 /mnt/home", "chmod 0755 /mnt/agents",
	} {
		if !strings.Contains(strings.Join(r.argvs(), "\n"), want) {
			t.Errorf("commands are missing %q", want)
		}
	}
}

func TestRunStopsAtTheFirstFailure(t *testing.T) {
	p, r := fixture(t)
	r.fail["disko"] = fmt.Errorf("exit status 1")
	opts := runOptions(t, p, r, false)
	opts.Exists = func(string) bool { return true }
	err := Run(context.Background(), opts)
	var step *StepError
	if !errors.As(err, &step) || step.Step != stepEvaluate || ExitCode(err) != 1 {
		t.Fatalf("Run = %v, want the Evaluate step to fail with exit 1", err)
	}
	// disko --dry-run ran, then nothing destructive.
	argvs := r.argvs()
	if len(argvs) != 2 || !strings.HasPrefix(argvs[1], "disko --dry-run") {
		t.Errorf("commands = %v", argvs)
	}
	if _, statErr := os.Stat(p.DoneFile); statErr == nil {
		t.Error("a failed run left a done file")
	}
}

// The profile nixos-install registers is a link chain ending in an absolute
// /nix/store path. Resolved from the installer that path does not exist (the
// store is the target's), so verify must look at the link, not its target.
func TestRunVerifiesTheProfileLinkWithoutFollowingIt(t *testing.T) {
	p, r := fixture(t)
	opts := runOptions(t, p, r, false)
	opts.Exists = func(string) bool { return true }
	os.MkdirAll(filepath.Dir(p.ProfilesLink), 0o755)
	os.MkdirAll(p.Target+"/nix/store", 0o755)
	if err := os.Symlink(p.Target+"/nix/store/system-closure", p.ProfilesLink); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, statErr := os.Stat(p.DoneFile); statErr != nil {
		t.Error("the run did not leave a done file")
	}
}

func TestRunStopsWhenTheHomeBuildFails(t *testing.T) {
	p, r := fixture(t)
	r.fail["nix"] = fmt.Errorf("exit status 1")
	opts := runOptions(t, p, r, false)
	opts.Exists = func(string) bool { return true }
	err := Run(context.Background(), opts)
	var step *StepError
	if !errors.As(err, &step) || step.Step != stepHome || ExitCode(err) != 1 {
		t.Fatalf("Run = %v, want the Home environment step to fail", err)
	}
	if _, statErr := os.Stat(p.HomeMarker); statErr == nil {
		t.Error("a failed home build left the activation marker")
	}
	if _, statErr := os.Stat(p.DoneFile); statErr == nil {
		t.Error("a failed home build left a done file")
	}
}

func TestRunRejectsAnUnexpectedHomeGenerationPath(t *testing.T) {
	p, r := fixture(t)
	r.outputs["nix"] = "/nix/store/not-a-home-manager-generation\n"
	opts := runOptions(t, p, r, false)
	opts.Exists = func(string) bool { return true }
	err := Run(context.Background(), opts)
	var step *StepError
	if !errors.As(err, &step) || step.Step != stepHome {
		t.Fatalf("Run = %v, want the Home environment step to reject the path", err)
	}
	if _, statErr := os.Stat(p.HomeMarker); statErr == nil {
		t.Error("an invalid home generation left the activation marker")
	}
}

func TestRunStopsWhenAMountPointIsMissing(t *testing.T) {
	p, r := fixture(t)
	r.fail["mountpoint"] = fmt.Errorf("exit status 1")
	opts := runOptions(t, p, r, false)
	opts.Exists = func(string) bool { return true }
	err := Run(context.Background(), opts)
	var step *StepError
	if !errors.As(err, &step) || step.Step != stepPartition {
		t.Fatalf("Run = %v, want the Partition step to fail", err)
	}
	for _, c := range r.calls {
		if c.argv[0] == "nixos-install" {
			t.Error("nixos-install ran although a mount point was missing")
		}
	}
	if !strings.Contains(err.Error(), "/mnt is not mounted") {
		t.Errorf("the error does not name the mount point: %v", err)
	}
}
