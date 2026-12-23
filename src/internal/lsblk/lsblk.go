// Package lsblk parses the lsblk output the installer relies on. It is pure:
// the engine runs the commands (see engine.Inspect) and hands the bytes here.
package lsblk

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Disk is one entry of the whole-disk listing.
type Disk struct {
	Name   string
	Size   int64 // bytes
	Model  string
	Serial string
	Tran   string // nvme, sata, usb, ...
	Type   string // disk, rom, loop, ...
	// Rotational is the kernel's spinning-media flag; it is false for
	// nvme, ssd and usb flash.
	Rotational bool
	// Mountpoints are where the disk itself is mounted. A partition's
	// mounts are on the partition, under Children.
	Mountpoints []string
	// Children are the partitions (and the mappings and volumes inside
	// them) that lsblk nests under the disk.
	Children []Child
}

// Child is one device below a disk in lsblk's tree: a partition, a LUKS
// mapping, an LVM volume, or whatever else sits on the disk.
type Child struct {
	Name        string
	Size        int64    // bytes
	Type        string   // part, crypt, lvm, ...
	FSType      string   // vfat, crypto_LUKS, btrfs, ...
	PartLabel   string   // GPT partition label (PARTLABEL), empty if unset
	Mountpoints []string // where it is mounted; "[SWAP]" means swap
	Children    []Child
}

// AllMountpoints is every mount point on the disk or anywhere under it,
// the disk's own first. "[SWAP]" is included: it says the disk is in use.
func (d Disk) AllMountpoints() []string {
	mounts := append([]string(nil), d.Mountpoints...)
	var walk func([]Child)
	walk = func(children []Child) {
		for _, c := range children {
			mounts = append(mounts, c.Mountpoints...)
			walk(c.Children)
		}
	}
	walk(d.Children)
	return mounts
}

// AllPartLabels is every GPT partition label on the disk or anywhere under it.
func (d Disk) AllPartLabels() []string {
	var labels []string
	var walk func([]Child)
	walk = func(children []Child) {
		for _, c := range children {
			if c.PartLabel != "" {
				labels = append(labels, c.PartLabel)
			}
			walk(c.Children)
		}
	}
	walk(d.Children)
	return labels
}

// InUse reports whether the disk already holds something: any partition or
// mapping, or a mount anywhere in its tree. The disk picker flags these
// before a person wipes them.
func (d Disk) InUse() bool {
	return len(d.Children) > 0 || len(d.AllMountpoints()) > 0
}

// Label is how the disk picker shows a disk.
func (d Disk) Label() string {
	parts := []string{"/dev/" + d.Name, GiB(d.Size)}
	if d.Model != "" {
		parts = append(parts, d.Model)
	}
	if d.Serial != "" {
		parts = append(parts, "serial "+d.Serial)
	}
	return strings.Join(parts, "  ")
}

// GiB renders a byte count with one decimal.
func GiB(bytes int64) string {
	return strconv.FormatFloat(float64(bytes)/(1<<30), 'f', 1, 64) + " GiB"
}

type blockDevice struct {
	Name        string        `json:"name"`
	Size        int64         `json:"size"`
	Model       string        `json:"model"`
	Serial      string        `json:"serial"`
	Tran        string        `json:"tran"`
	Type        string        `json:"type"`
	FSType      string        `json:"fstype"`
	PartLabel   string        `json:"partlabel"`
	Rota        bool          `json:"rota"`
	Mountpoints []string      `json:"mountpoints"`
	Children    []blockDevice `json:"children"`
}

// mounts keeps the entries lsblk printed for a device: nulls, which decode
// to "", are dropped, and "[SWAP]" stays because it says the device is in use.
func mounts(in []string) []string {
	var out []string
	for _, m := range in {
		if m != "" {
			out = append(out, m)
		}
	}
	return out
}

// child converts a nested device, and everything under it, to a Child.
func (b blockDevice) child() Child {
	c := Child{Name: b.Name, Size: b.Size, Type: b.Type, FSType: b.FSType, PartLabel: b.PartLabel, Mountpoints: mounts(b.Mountpoints)}
	for _, ch := range b.Children {
		c.Children = append(c.Children, ch.child())
	}
	return c
}

type listing struct {
	Blockdevices []blockDevice `json:"blockdevices"`
}

// ParseDisks parses the output of DisksArgv.
func ParseDisks(data []byte) ([]Disk, error) {
	var l listing
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("lsblk listing: %w", err)
	}
	disks := make([]Disk, 0, len(l.Blockdevices))
	for _, b := range l.Blockdevices {
		if b.Name == "" {
			continue
		}
		d := Disk{Name: b.Name, Size: b.Size, Model: b.Model, Serial: b.Serial, Tran: b.Tran, Type: b.Type,
			Rotational: b.Rota, Mountpoints: mounts(b.Mountpoints)}
		for _, ch := range b.Children {
			d.Children = append(d.Children, ch.child())
		}
		disks = append(disks, d)
	}
	return disks, nil
}

// ParseMounts parses the output of MountsArgv and returns every mount point
// on the device or on one of its partitions.
func ParseMounts(data []byte) ([]string, error) {
	var l listing
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("lsblk mount list: %w", err)
	}
	var mounts []string
	var walk func([]blockDevice)
	walk = func(devs []blockDevice) {
		for _, b := range devs {
			for _, m := range b.Mountpoints {
				if m != "" && m != "[SWAP]" {
					mounts = append(mounts, m)
				}
			}
			walk(b.Children)
		}
	}
	walk(l.Blockdevices)
	return mounts, nil
}

// ParseSize parses the output of SizeArgv.
func ParseSize(data []byte) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("lsblk size %q: %w", strings.TrimSpace(string(data)), err)
	}
	return n, nil
}

// ParseName parses one bare name from lsblk's -n output (PKNAME), or "".
func ParseName(data []byte) string {
	return strings.TrimSpace(string(data))
}
