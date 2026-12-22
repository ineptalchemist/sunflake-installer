// Package hwlab is the guarded hardware runner for the LUKS lab: it decides
// which physical disks a run may touch, keeps one durable lock, records the
// run, and arms the boot that carries the run across a reboot.
//
// Identity is by serial and WWN, never by /dev/sdX letter: the kernel's
// letters are assigned in probe order and change between boots. Every rule
// here is pure (it takes an lsblk listing and returns messages), so the
// allowlist and the refusals are unit-testable on any machine.
package hwlab

import (
	"fmt"
	"sort"
	"strings"

	"sunflake/installer/internal/lsblk"
)

// The three disks of the lab, by serial. These are the only serials the
// runner will ever act on.
const (
	// TargetSerial is the Seagate ST2000DM008 the encrypted install goes to.
	TargetSerial = "ZFL22EVQ"
	// ScratchSerial is the PNY SSD that holds scratch space and the results.
	ScratchSerial = "PNY061822391501054BE"
	// SystemSerial is the SSD the running tower-amd-plain system boots
	// from. It is never a target, never scratch, never written.
	SystemSerial = "1919E18013E5"
)

// TargetModel is the model the target serial must come with, so a serial
// typo or a re-cased disk cannot silently pass.
const TargetModel = "ST2000DM008"

// Role is what a disk is in the lab.
type Role string

// The roles. A disk that matches no known serial is RoleForeign.
const (
	RoleTarget    Role = "target"    // the encrypted install target (sda)
	RoleScratch   Role = "scratch"   // scratch and results (sdb)
	RoleSystem    Role = "system"    // the running system disk (sdc): never touched
	RoleInstaller Role = "installer" // the USB the installer boots from
	RoleForeign   Role = "foreign"   // anything else
)

// Disk is one whole disk as the lab sees it: the kernel name, the stable
// identity, and what is on it.
type Disk struct {
	Name       string // the kernel name, e.g. "sda" (a label, not an identity)
	Path       string // /dev/<name>
	Serial     string
	WWN        string
	Model      string
	Size       int64
	Tran       string   // sata, usb, nvme, ...
	Type       string   // disk, rom, loop, ...
	ByID       []string // /dev/disk/by-id/... links that point at this disk
	Mounts     []string // mount points anywhere in the disk's tree
	ChildTypes []string // type of every child (part, crypt, lvm, ...)
	ChildPaths []string // stable by-id paths of every child device
	Role       Role
}

// ID is the stable identity string used in records and messages: the serial,
// with the WWN when the disk has one.
func (d Disk) ID() string {
	if d.WWN != "" {
		return fmt.Sprintf("serial=%s wwn=%s", d.Serial, d.WWN)
	}
	return "serial=" + d.Serial
}

// DevPath is the path to act on: the by-id link that carries the serial when
// udev made one, else /dev/<name>. The link is what keeps a step from hitting
// a different disk after a renumbering.
func DevPath(d Disk) string {
	for _, link := range d.ByID {
		if strings.Contains(link, d.Serial) {
			return link
		}
	}
	if d.Path != "" {
		return d.Path
	}
	return "/dev/" + d.Name
}

// Inventory turns an lsblk listing into the lab's disks, classifying each by
// its serial. installerName is the base name of the disk the installer runs
// from ("" when unknown); byID maps a kernel name to its by-id links.
func Inventory(disks []lsblk.Disk, installerName string, byID map[string][]string) []Disk {
	var out []Disk
	for _, d := range disks {
		if d.Type != "disk" {
			continue
		}
		hd := Disk{
			Name:   d.Name,
			Path:   "/dev/" + d.Name,
			Serial: d.Serial,
			Model:  d.Model,
			Size:   d.Size,
			Tran:   d.Tran,
			Type:   d.Type,
			ByID:   byID[d.Name],
			Mounts: d.AllMountpoints(),
		}
		for _, c := range d.Children {
			hd.ChildTypes = append(hd.ChildTypes, childTypes(c)...)
			hd.ChildPaths = append(hd.ChildPaths, childPaths(c, d.Serial, byID)...)
		}
		switch {
		case d.Name != "" && d.Name == installerName:
			hd.Role = RoleInstaller
		case d.Serial == TargetSerial:
			hd.Role = RoleTarget
		case d.Serial == ScratchSerial:
			hd.Role = RoleScratch
		case d.Serial == SystemSerial:
			hd.Role = RoleSystem
		default:
			hd.Role = RoleForeign
		}
		out = append(out, hd)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// childTypes flattens a child's type and every type under it.
func childTypes(c lsblk.Child) []string {
	types := []string{c.Type}
	for _, ch := range c.Children {
		types = append(types, childTypes(ch)...)
	}
	return types
}

// childPaths returns stable BOOT-ish paths for a child and its descendants:
// the parent's serial-bearing by-id link when udev made one, else the kernel
// name as a last resort.
func childPaths(c lsblk.Child, parentSerial string, byID map[string][]string) []string {
	out := []string{childPath(c, parentSerial, byID)}
	for _, ch := range c.Children {
		out = append(out, childPaths(ch, parentSerial, byID)...)
	}
	return out
}

func childPath(c lsblk.Child, parentSerial string, byID map[string][]string) string {
	for _, link := range byID[c.Name] {
		if strings.Contains(link, parentSerial) {
			return link
		}
	}
	if links := byID[c.Name]; len(links) > 0 {
		return links[0]
	}
	return "/dev/" + c.Name
}

// Resolve finds the one disk with role. It refuses when there is none, or
// when more than one disk claims it: a duplicated serial is exactly the case
// where picking one would be a guess.
func Resolve(inv []Disk, role Role) (Disk, error) {
	var found []Disk
	for _, d := range inv {
		if d.Role == role {
			found = append(found, d)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return Disk{}, fmt.Errorf("no disk in the inventory has role %s", role)
	}
	names := make([]string, len(found))
	for i, d := range found {
		names[i] = d.Name
	}
	return Disk{}, fmt.Errorf("more than one disk has role %s (%s); refusing to guess", role, strings.Join(names, ", "))
}

// CheckForRole is every rule about using d as role, as refusal messages.
// It looks only at d and the role: the inventory facts are already in it.
func CheckForRole(d Disk, role Role) []string {
	var errs []string
	// The running system disk is never anything but the system.
	if d.Serial == SystemSerial && role != RoleSystem {
		errs = append(errs, fmt.Sprintf("%s carries the running system disk (serial %s); it is never a %s", d.Path, SystemSerial, role))
	}
	switch {
	case d.Type != "disk":
		errs = append(errs, fmt.Sprintf("%s is a %s, not a whole disk", d.Path, orDefault(d.Type, "device")))
	case d.Serial == "":
		errs = append(errs, fmt.Sprintf("%s has no serial: it cannot be identified stably", d.Path))
	}
	if d.Tran == "usb" && role != RoleInstaller {
		errs = append(errs, fmt.Sprintf("%s is a USB disk; the installer medium is never a %s", d.Path, role))
	}
	if len(d.Mounts) > 0 {
		errs = append(errs, fmt.Sprintf("%s has mounted filesystems (%s); unmount them first", d.Path, strings.Join(d.Mounts, ", ")))
	}
	for _, typ := range d.ChildTypes {
		switch typ {
		case "crypt", "lvm":
			errs = append(errs, fmt.Sprintf("%s has an active %s mapping; close it first", d.Path, typ))
		}
	}
	if role == RoleTarget {
		if d.Serial != TargetSerial {
			errs = append(errs, fmt.Sprintf("%s is %s, not the target (serial %s)", d.Path, d.ID(), TargetSerial))
		} else if d.Model != "" && !strings.Contains(d.Model, TargetModel) {
			errs = append(errs, fmt.Sprintf("%s says serial %s but is %q, not a %s", d.Path, TargetSerial, d.Model, TargetModel))
		}
	}
	if role == RoleScratch && d.Serial != ScratchSerial {
		errs = append(errs, fmt.Sprintf("%s is %s, not the scratch disk (serial %s)", d.Path, d.ID(), ScratchSerial))
	}
	return errs
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
