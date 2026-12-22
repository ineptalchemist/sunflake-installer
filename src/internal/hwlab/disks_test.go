package hwlab

import (
	"strings"
	"testing"

	"sunflake/installer/internal/lsblk"
)

func fixtureDisks() []lsblk.Disk {
	return []lsblk.Disk{
		{Name: "sda", Size: 2000398934016, Model: "ST2000DM008-2FR102", Serial: "ZFL22EVQ", Tran: "sata", Type: "disk",
			Children: []lsblk.Child{
				{Name: "sda1", Type: "part", FSType: "vfat"},
				{Name: "sda2", Type: "part", FSType: "crypto_LUKS"},
			}},
		{Name: "sdb", Size: 120034123776, Model: "PNY CS900 120GB SSD", Serial: "PNY061822391501054BE", Tran: "sata", Type: "disk"},
		{Name: "sdc", Size: 240057409536, Model: "CT240BX500SSD1", Serial: "1919E18013E5", Tran: "sata", Type: "disk",
			Children: []lsblk.Child{
				{Name: "sdc1", Type: "part", FSType: "vfat", Mountpoints: []string{"/boot"}},
				{Name: "sdc2", Type: "part", FSType: "btrfs", Mountpoints: []string{"/", "/nix", "/home"}},
			}},
		{Name: "sdd", Size: 31180455936, Model: "USB 3.2.1 FD", Serial: "071C567AAD1FE553", Tran: "usb", Type: "disk",
			Children: []lsblk.Child{
				{Name: "sdd1", Type: "part", FSType: "iso9660", Mountpoints: []string{"/iso"}},
			}},
		{Name: "zram0", Size: 1 << 30, Type: "disk"},
	}
}

func fixtureByID() map[string][]string {
	return map[string][]string{
		"sda":  {"/dev/disk/by-id/wwn-0x5000c500c563c3a0", "/dev/disk/by-id/ata-ST2000DM008-2FR102_ZFL22EVQ"},
		"sda1": {"/dev/disk/by-id/ata-ST2000DM008-2FR102_ZFL22EVQ-part1"},
		"sda2": {"/dev/disk/by-id/ata-ST2000DM008-2FR102_ZFL22EVQ-part2"},
		"sdb":  {"/dev/disk/by-id/wwn-0x5f8db4c0618054be", "/dev/disk/by-id/ata-PNY_CS900_120GB_SSD_PNY061822391501054BE"},
		"sdc":  {"/dev/disk/by-id/ata-CT240BX500SSD1_1919E18013E5"},
		"sdc1": {"/dev/disk/by-id/ata-CT240BX500SSD1_1919E18013E5-part1"},
		"sdc2": {"/dev/disk/by-id/ata-CT240BX500SSD1_1919E18013E5-part2"},
		"sdd":  {"/dev/disk/by-id/usb-PNY_USB_3.2.1_FD_071C567AAD1FE553-0:0"},
		"sdd1": {"/dev/disk/by-id/usb-PNY_USB_3.2.1_FD_071C567AAD1FE553-0:0-part1"},
	}
}

func roleOf(t *testing.T, inv []Disk, name string) Role {
	t.Helper()
	for _, d := range inv {
		if d.Name == name {
			return d.Role
		}
	}
	t.Fatalf("disk %s not in the inventory", name)
	return ""
}

func TestInventoryClassifiesBySerialNotByLetter(t *testing.T) {
	disks := fixtureDisks()
	// The kernel renames the disks: the same hardware under other letters.
	disks[0].Name, disks[1].Name, disks[2].Name = "sdc", "sdb", "sda"
	inv := Inventory(disks, "sdd", map[string][]string{
		"sdc": {"/dev/disk/by-id/ata-ST2000DM008-2FR102_ZFL22EVQ"},
		"sdb": {"/dev/disk/by-id/ata-PNY_CS900_120GB_SSD_PNY061822391501054BE"},
		"sda": {"/dev/disk/by-id/ata-CT240BX500SSD1_1919E18013E5"},
	})
	if got := roleOf(t, inv, "sdc"); got != RoleTarget {
		t.Errorf("the Seagate under sdc is %q, want target", got)
	}
	if got := roleOf(t, inv, "sda"); got != RoleSystem {
		t.Errorf("the system SSD under sda is %q, want system", got)
	}
	if got := roleOf(t, inv, "sdb"); got != RoleScratch {
		t.Errorf("the PNY under sdb is %q, want scratch", got)
	}
	if got := roleOf(t, inv, "sdd"); got != RoleInstaller {
		t.Errorf("the USB is %q, want installer", got)
	}
	if got := roleOf(t, inv, "zram0"); got != RoleForeign {
		t.Errorf("zram0 is %q, want foreign", got)
	}
}

func TestResolveNeedsExactlyOneDisk(t *testing.T) {
	inv := Inventory(fixtureDisks(), "sdd", fixtureByID())
	d, err := Resolve(inv, RoleTarget)
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "sda" || d.Serial != TargetSerial {
		t.Errorf("target = %+v", d)
	}
	// Two disks claiming the target serial: refuse rather than pick one.
	dup := append(fixtureDisks(), lsblk.Disk{Name: "sde", Type: "disk", Serial: TargetSerial})
	if _, err := Resolve(Inventory(dup, "sdd", nil), RoleTarget); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Errorf("duplicate target serial: err = %v, want a refusal", err)
	}
	// Missing disk: a refusal, not a panic.
	if _, err := Resolve(Inventory(fixtureDisks()[1:], "sdd", nil), RoleTarget); err == nil {
		t.Error("Resolve found a target that is not there")
	}
}

func TestCheckForRoleRefuses(t *testing.T) {
	inv := Inventory(fixtureDisks(), "sdd", fixtureByID())
	byName := map[string]Disk{}
	for _, d := range inv {
		byName[d.Name] = d
	}

	target := byName["sda"]
	if got := CheckForRole(target, RoleTarget); len(got) != 0 {
		t.Errorf("the clean target is refused: %v", got)
	}

	// Mounted anywhere in its tree: refused.
	mounted := target
	mounted.Mounts = []string{"/mnt/old"}
	if got := CheckForRole(mounted, RoleTarget); len(got) == 0 || !strings.Contains(strings.Join(got, " "), "mounted") {
		t.Errorf("a mounted target is not refused: %v", got)
	}

	// An active dm/LVM mapping under it: refused.
	busy := target
	busy.ChildTypes = []string{"part", "crypt", "lvm"}
	if got := CheckForRole(busy, RoleTarget); len(got) == 0 || !strings.Contains(strings.Join(got, " "), "mapping") {
		t.Errorf("a target with an active mapping is not refused: %v", got)
	}

	// The running system disk can never be a target or scratch, whatever
	// the caller claims.
	sys := byName["sdc"]
	for _, role := range []Role{RoleTarget, RoleScratch} {
		if got := CheckForRole(sys, role); len(got) == 0 || !strings.Contains(strings.Join(got, " "), "running system") {
			t.Errorf("the system disk as %s is not refused: %v", role, got)
		}
	}

	// A USB disk is never a target.
	usb := byName["sdd"]
	if got := CheckForRole(usb, RoleTarget); len(got) == 0 || !strings.Contains(strings.Join(got, " "), "USB") {
		t.Errorf("a USB disk as target is not refused: %v", got)
	}

	// No serial: unidentifiable, so never allowed.
	anon := Disk{Name: "sdx", Path: "/dev/sdx", Type: "disk"}
	if got := CheckForRole(anon, RoleTarget); len(got) == 0 || !strings.Contains(strings.Join(got, " "), "serial") {
		t.Errorf("a disk without a serial is not refused: %v", got)
	}

	// A partition or a dm device: not a whole disk.
	part := Disk{Name: "sda1", Path: "/dev/sda1", Type: "part", Serial: TargetSerial}
	if got := CheckForRole(part, RoleTarget); len(got) == 0 || !strings.Contains(strings.Join(got, " "), "not a whole disk") {
		t.Errorf("a partition is not refused: %v", got)
	}
}

func TestDevPathPrefersTheSerialLink(t *testing.T) {
	inv := Inventory(fixtureDisks(), "sdd", fixtureByID())
	for _, d := range inv {
		if d.Name != "sda" {
			continue
		}
		if got := DevPath(d); got != "/dev/disk/by-id/ata-ST2000DM008-2FR102_ZFL22EVQ" {
			t.Errorf("DevPath = %q", got)
		}
	}
	// No by-id links: fall back to the kernel name.
	if got := DevPath(Disk{Name: "sdx"}); got != "/dev/sdx" {
		t.Errorf("DevPath without links = %q", got)
	}
}
