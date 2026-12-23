package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"sunflake/installer/internal/answers"
	"sunflake/installer/internal/hosts"
	"sunflake/installer/internal/lsblk"
)

// MinDiskBytes is the smallest disk the installer accepts: tower's layout
// reserves 128 GiB for the vault at the end of the disk.
const MinDiskBytes = 150 << 30

// devicePattern is what a disk path may look like. Matching it is what keeps
// the device string from injecting Nix into disk.nix (see DiskWrapper).
var devicePattern = regexp.MustCompile(`^/dev/[A-Za-z0-9/._-]+$`)

// MountPoints must all be mount points once disko is done.
var MountPoints = []string{"/mnt", "/mnt/boot", "/mnt/nix", "/mnt/home", "/mnt/agents", "/mnt/data"}

// Environment is the fixed state of the installer medium that the pre-flight
// looks at, gathered before any rule runs so the rules stay pure.
type Environment struct {
	UEFI          bool     // /sys/firmware/efi exists
	Flake         bool     // /iso/sunflake/flake.nix exists
	DiskoConfig   bool     // the host's _disko.nix exists on the medium
	MissingInputs []string // private inputs without a /iso/repos/<name>
}

// DiskProbe is what the machine says about the chosen disk.
type DiskProbe struct {
	Disks []lsblk.Disk // every whole disk lsblk lists
	// Resolved is the base name of the device after following symlinks
	// (/dev/disk/by-id/… → sdb). It is what lsblk was asked about.
	Resolved string
	Size     int64    // bytes
	Mounts   []string // mount points on the device or any of its partitions
	// InstallerDisk is the base name of the disk carrying the installer
	// (the one with the `sunflake-installer` label), "" when that is unknown.
	InstallerDisk string
}

// ListDisks is the disk picker's data: the whole disks lsblk lists, and the
// base name of the disk the installer is running from.
func ListDisks(ctx context.Context, r Runner, installerLabel string) (disks []lsblk.Disk, installer string, err error) {
	if disks, err = listDisks(ctx, r); err != nil {
		return nil, "", err
	}
	installer, err = installerDisk(ctx, r, installerLabel)
	if err != nil {
		// Not on the installer medium: the picker still works, it just
		// cannot leave the installer's own disk out.
		return disks, "", nil
	}
	return disks, installer, nil
}

// listDisks runs the whole-disk listing. There is no -d: lsblk nests each
// disk's partitions (and mappings) under it, which is what the disk screen
// flags and what Inspect reads the mount points from.
func listDisks(ctx context.Context, r Runner) ([]lsblk.Disk, error) {
	data, err := r.Output(ctx, "lsblk", "--json", "-b", "-o", "NAME,SIZE,MODEL,SERIAL,TRAN,TYPE,FSTYPE,MOUNTPOINTS,ROTA,PARTLABEL")
	if err != nil {
		return nil, fmt.Errorf("listing disks: %w", err)
	}
	disks, err := lsblk.ParseDisks(data)
	if err != nil {
		return nil, err
	}
	return disks, nil
}

// diskMounts is every mount point on disk or under it, from a listing.
func diskMounts(disks []lsblk.Disk, name string) []string {
	for _, d := range disks {
		if d.Name == name {
			return d.AllMountpoints()
		}
	}
	return nil
}

// Inspect gathers DiskProbe for disk.
func Inspect(ctx context.Context, r Runner, installerLabel, disk string) (DiskProbe, error) {
	var p DiskProbe
	resolved := disk
	if real, err := filepath.EvalSymlinks(disk); err == nil {
		resolved = real
	}
	p.Resolved = filepath.Base(resolved)

	var data []byte
	var err error
	if p.Disks, err = listDisks(ctx, r); err != nil {
		return p, err
	}

	p.Mounts = diskMounts(p.Disks, p.Resolved)

	data, err = r.Output(ctx, "lsblk", "-dbno", "SIZE", resolved)
	if err != nil {
		return p, fmt.Errorf("reading the size of %s: %w", disk, err)
	}
	if p.Size, err = lsblk.ParseSize(data); err != nil {
		return p, err
	}

	p.InstallerDisk, err = installerDisk(ctx, r, installerLabel)
	return p, err
}

// installerDisk returns the base name of the disk that carries the installer
// label: the partition's parent when the ISO was written to a USB stick, the
// device itself when it is a CD-ROM.
func installerDisk(ctx context.Context, r Runner, label string) (string, error) {
	device, err := filepath.EvalSymlinks(label)
	if err != nil {
		return "", fmt.Errorf("no installer medium at %s: this program only runs from the sunflake installer ISO", label)
	}
	data, err := r.Output(ctx, "lsblk", "-no", "PKNAME", device)
	if err != nil {
		return "", fmt.Errorf("locating the installer medium: %w", err)
	}
	if parent := lsblk.ParseName(data); parent != "" {
		return parent, nil
	}
	return filepath.Base(device), nil
}

// InstallableDisks is the disk picker's list: whole disks that are not on
// USB and not the one the installer is running from.
func InstallableDisks(disks []lsblk.Disk, installerDisk string) []lsblk.Disk {
	var out []lsblk.Disk
	for _, d := range disks {
		if d.Type != "disk" || d.Tran == "usb" || d.Name == installerDisk {
			continue
		}
		out = append(out, d)
	}
	return out
}

// CheckEnvironment applies the rules that do not depend on the answers.
func CheckEnvironment(env Environment, host *hosts.Host) []string {
	var errs []string
	if !env.UEFI {
		errs = append(errs, "the machine did not boot in UEFI mode (/sys/firmware/efi is missing); switch the firmware to UEFI boot")
	}
	if !env.Flake {
		errs = append(errs, "/iso/sunflake/flake.nix is missing: this is not the sunflake installer medium")
	}
	if !env.DiskoConfig {
		errs = append(errs, fmt.Sprintf("the host's disk layout %s is missing from the installer medium", host.DiskoConfig))
	}
	for _, name := range env.MissingInputs {
		errs = append(errs, fmt.Sprintf("private input %q has no source at /iso/repos/%s", name, name))
	}
	return errs
}

// CheckDisk applies the rules about the chosen disk. devExists and sysBlock
// say whether /dev/<name> and /sys/block/<name> exist; probe is what Inspect
// found, and may be the zero value.
func CheckDisk(a answers.Answers, host *hosts.Host, probe DiskProbe, devExists, sysBlock bool) []string {
	var errs []string
	disk := a.Disk
	if !plainDevice(disk) {
		return append(errs, fmt.Sprintf("disk %q is not a plain /dev/ path", disk))
	}
	if !devExists || !sysBlock {
		errs = append(errs, fmt.Sprintf("disk %q is not a whole-disk device", disk))
	}
	var listed *lsblk.Disk
	for i := range probe.Disks {
		if probe.Disks[i].Name == probe.Resolved {
			listed = &probe.Disks[i]
		}
	}
	switch {
	case listed == nil:
		errs = append(errs, fmt.Sprintf("lsblk does not list /dev/%s as a disk", probe.Resolved))
	case listed.Type != "disk":
		errs = append(errs, fmt.Sprintf("/dev/%s is a %s device, not a disk", probe.Resolved, listed.Type))
	}
	if probe.InstallerDisk != "" && probe.InstallerDisk == probe.Resolved {
		errs = append(errs, fmt.Sprintf("disk %q is the one the installer is running from", disk))
	}
	if len(probe.Mounts) > 0 {
		errs = append(errs, fmt.Sprintf("disk %q has mounted partitions (%s); unmount them or choose another disk", disk, strings.Join(probe.Mounts, ", ")))
	}
	if host != nil {
		for _, other := range probe.Disks {
			if other.Name == probe.Resolved {
				continue
			}
			have := map[string]bool{}
			for _, label := range other.AllPartLabels() {
				have[label] = true
			}
			for _, label := range host.PartitionLabels {
				if have[label] {
					errs = append(errs, fmt.Sprintf("partition label %q already exists on /dev/%s, another attached disk; relabel or detach that disk before installing", label, other.Name))
				}
			}
		}
	}
	if a.Confirm != answers.ExpectedConfirm(disk) {
		errs = append(errs, fmt.Sprintf("confirm is not exactly %q", answers.ExpectedConfirm(disk)))
	}
	if probe.Size < MinDiskBytes {
		errs = append(errs, fmt.Sprintf("disk %q is %s; the layout needs at least %s", disk, lsblk.GiB(probe.Size), lsblk.GiB(MinDiskBytes)))
	}
	return errs
}

// lookEnvironment gathers the fixed state from the machine.
func lookEnvironment(p Paths, host *hosts.Host, table *hosts.Table, exists func(string) bool) Environment {
	env := Environment{
		UEFI:        exists(p.UEFIDir),
		Flake:       exists(filepath.Join(p.IsoRoot, "flake.nix")),
		DiskoConfig: exists(filepath.Join(p.IsoRoot, host.DiskoConfig)),
	}
	for _, name := range table.PrivateInputs {
		if !exists(filepath.Join(p.IsoRepos, name)) {
			env.MissingInputs = append(env.MissingInputs, name)
		}
	}
	return env
}

// lookDisk gathers the two existence facts about the device path: /dev/<…>
// is a block device (not a character device such as a tty), and
// /sys/block/<name> is there, which is only true for whole disks.
func lookDisk(a answers.Answers, exists func(string) bool) (dev, sysBlock bool) {
	if !plainDevice(a.Disk) {
		return false, false
	}
	sysBlock = exists("/sys/block/" + filepath.Base(a.Disk))
	if !exists(a.Disk) {
		return false, sysBlock
	}
	info, err := os.Stat(a.Disk)
	if err == nil && info.Mode()&os.ModeDevice != 0 && info.Mode()&os.ModeCharDevice == 0 {
		dev = true
	}
	return dev, sysBlock
}
