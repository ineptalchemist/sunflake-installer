package hwlab

import (
	"fmt"
	"strings"
)

// Machine is the lab as the planner sees it: the inventory, the state
// directory, and the firmware's boot state. The runner fills it from the real
// machine; the tests fill it from fixtures.
type Machine struct {
	Inventory []Disk
	StateDir  string
	UEFI      UEFIState
	// InstallerISO is the test image's store path, for the arm step.
	InstallerISO string
}

// UEFIState is the firmware's boot configuration.
type UEFIState struct {
	Entries []BootEntry
	Order   string
	Current string
	Next    string
	// Err is set when the efivars cannot be read (no EFI, no permission).
	Err string
}

// Request is one thing a caller asks the runner to do. TargetSerial is only
// a claim: the runner refuses it when it is not the lab's target.
type Request struct {
	Op           string
	TargetSerial string
	Commit       string
	ISO          string
	ArmEntry     string
	Test         string
	Host         string
}

// PlannedStep is one step of what a run would do.
type PlannedStep struct {
	Kind    string // "inventory", "lock", "approval", "wipe", "install", ...
	Detail  string // what it would do; never a secret
	Path    string // the stable device path this step acts on, if any
	Allowed bool   // false when the run is refused at this step
	Reason  string // why it is refused
}

// RunPlan is a whole run as data: the steps in order and whether it may run.
type RunPlan struct {
	Op       string
	Writes   bool // the plan changes a disk
	Allowed  bool // every step is allowed
	Steps    []PlannedStep
	Refusals []string
	// Disk is the resolved target, when the operation needs one.
	Disk Disk
	// Run is the record the run would write.
	Run *Run
}

// ReadOnlyOp maps a read-only operation from the command line.
func ReadOnlyOp(s string) bool { return s == "inventory" || s == "dry-run" }

// Plan is the dry-run and the real run's shared decision: it resolves the
// disks, applies every rule and the approval, and returns the steps. It never
// touches anything.
func Plan(m Machine, req Request) RunPlan {
	op, ok := KnownOp(req.Op)
	p := RunPlan{Op: req.Op}
	if !ok && !ReadOnlyOp(req.Op) {
		p.Refusals = append(p.Refusals, fmt.Sprintf("unknown operation %q", req.Op))
		p.Steps = append(p.Steps, PlannedStep{Kind: "refuse", Detail: "unknown operation", Reason: p.Refusals[0]})
		return p
	}
	run := NewRun(req.Host, req.Test)
	run.Commit, run.ISO = req.Commit, req.ISO
	p.Run = run

	// The mapping is discovered and logged at every run, by serial.
	for _, d := range m.Inventory {
		p.Steps = append(p.Steps, PlannedStep{
			Kind:    "inventory",
			Detail:  fmt.Sprintf("%s %s %s %s", d.Name, d.ID(), orDefault(d.Model, "?"), roleLine(d)),
			Allowed: true,
		})
	}
	if op == OpArmBoot {
		p.Steps = append(p.Steps, PlannedStep{Kind: "lock", Detail: "take the one-run lock in " + m.StateDir, Allowed: true})
		p.stepsArmBoot(m, req)
		p.finish()
		return p
	}
	if ReadOnlyOp(req.Op) {
		p.finish()
		return p
	}

	// A request can name a serial as a claim. Naming the running system
	// disk is refused outright, before any role is resolved: no operation
	// the runner offers is ever for it.
	if req.TargetSerial == SystemSerial {
		reason := fmt.Sprintf("serial %s is the running system disk; the runner never touches it", SystemSerial)
		p.Refusals = append(p.Refusals, reason)
		p.Steps = append(p.Steps, PlannedStep{Kind: string(op), Detail: "refuse the running system disk", Reason: reason})
		p.finish()
		return p
	}

	// Every other operation needs a whole disk: resolve it by role.
	role := RoleTarget
	if op == OpProvision {
		role = RoleScratch
	}
	disk, err := Resolve(m.Inventory, role)
	needsDisk := op == OpWipe || op == OpInstall || op == OpProvision
	if err != nil {
		if needsDisk {
			p.Refusals = append(p.Refusals, err.Error())
			p.Steps = append(p.Steps, PlannedStep{Kind: string(op), Detail: "no disk to act on", Reason: err.Error()})
		}
	} else if needsDisk {
		p.Disk = disk
		run.TargetSerial, run.TargetModel, run.TargetPath = disk.Serial, disk.Model, disk.Path
		if d, err := Resolve(m.Inventory, RoleSystem); err == nil {
			run.SystemSerial, run.SystemPath = d.Serial, d.Path
		} else {
			run.SystemSerial = SystemSerial
		}
		if d, err := Resolve(m.Inventory, RoleScratch); err == nil {
			run.ScratchSerial, run.ScratchPath = d.Serial, d.Path
		}
		if d, err := Resolve(m.Inventory, RoleInstaller); err == nil {
			run.InstallerPath = d.Path
		}
		if req.TargetSerial != "" && req.TargetSerial != disk.Serial {
			p.Refusals = append(p.Refusals, fmt.Sprintf("the request names serial %s, but the %s disk is %s", req.TargetSerial, role, disk.Serial))
		}
		for _, r := range CheckForRole(disk, role) {
			p.Refusals = append(p.Refusals, r)
		}
	}

	// The durable lock is step one of any real run; the dry-run shows it.
	p.Steps = append(p.Steps, PlannedStep{Kind: "lock", Detail: "take the one-run lock in " + m.StateDir, Allowed: true})

	if op.destructive() || op == OpArmBoot {
		o := Operation{Kind: op, TargetSerial: p.Disk.Serial, Commit: req.Commit, ISO: req.ISO}
		if p.Disk.Serial == "" {
			o.TargetSerial = req.TargetSerial
		}
		reasons := RequireApproval(m.StateDir, o)
		allowed := len(reasons) == 0
		detail := fmt.Sprintf("recorded human approval for `%s`", o)
		p.Steps = append(p.Steps, PlannedStep{Kind: "approval", Detail: detail, Allowed: allowed, Reason: strings.Join(reasons, "; ")})
		if !allowed {
			p.Refusals = append(p.Refusals, reasons...)
		}
	}

	if needsDisk && p.Disk.Name != "" {
		p.stepsDisk(op)
	}
	p.finish()
	return p
}

// stepsArmBoot is the arm-boot plan: read the entries, pick the one for the
// test image, set BootNext.
func (p *RunPlan) stepsArmBoot(m Machine, req Request) {
	if m.UEFI.Err != "" {
		p.Refusals = append(p.Refusals, "cannot read the UEFI boot entries: "+m.UEFI.Err)
		p.Steps = append(p.Steps, PlannedStep{Kind: "arm-boot", Detail: "read the UEFI entries", Reason: m.UEFI.Err})
		return
	}
	entry := req.ArmEntry
	var found *BootEntry
	for i := range m.UEFI.Entries {
		if m.UEFI.Entries[i].Number == entry {
			found = &m.UEFI.Entries[i]
		}
	}
	if found == nil {
		reason := fmt.Sprintf("no Boot%s entry in the firmware", entry)
		p.Refusals = append(p.Refusals, reason)
		p.Steps = append(p.Steps, PlannedStep{Kind: "arm-boot", Detail: "arm Boot" + entry, Reason: reason})
		return
	}
	p.Run.UEFIEntry = found.Number
	p.Run.BootDepends = BootDependsOneShot
	p.Run.BootNext = found.Number
	p.Steps = append(p.Steps, PlannedStep{
		Kind:    "arm-boot",
		Detail:  fmt.Sprintf("set BootNext=%s (%s) for one boot, then the order %s applies", found.Number, found.Name(), m.UEFI.Order),
		Allowed: true,
	})
	p.Steps = append(p.Steps, PlannedStep{
		Kind:   "disarm",
		Detail: "after the run: BootNext is consumed by the firmware; the results on sdb record the boot that ran",
		// The post-install check boots the installed disk's own entry,
		// with no installer medium: that is a separate, attended step.
		Allowed: true,
	})
	p.Steps = append(p.Steps, PlannedStep{
		Kind:    "boot-check",
		Detail:  "post-install: boot the installed disk from its own entry (Boot" + found.Number + " is the installer, not it), with no installer medium",
		Allowed: true,
	})
}

// stepsDisk is the plan of the disk operations, all of them on the resolved
// target or scratch disk.
func (p *RunPlan) stepsDisk(op OpKind) {
	d := p.Disk
	dev := DevPath(d)
	switch op {
	case OpProvision:
		p.Writes = true
		// mkfs.vfat writes the label in the same command; there is no
		// separate label step for the executor to run.
		p.Steps = append(p.Steps,
			PlannedStep{Kind: "provision-results", Detail: fmt.Sprintf("make a small vfat filesystem labelled %s on %s (%s)", ResultsLabel, dev, d.ID()), Allowed: len(p.Refusals) == 0},
		)
	case OpWipe:
		p.Writes = true
		// Wipe existing child signatures before removing the partition
		// table. Once the table is gone, disko cannot see the old children,
		// and a recreated partition at the same offset would keep its old
		// vfat/LUKS signature and skip formatting.
		for _, child := range d.ChildPaths {
			p.Steps = append(p.Steps, PlannedStep{
				Kind:    "wipe-partition",
				Path:    child,
				Detail:  fmt.Sprintf("remove any filesystem/LUKS signature on %s (partition of %s)", child, d.ID()),
				Allowed: len(p.Refusals) == 0,
			})
		}
		p.Steps = append(p.Steps,
			PlannedStep{Kind: "wipe", Detail: fmt.Sprintf("destroy the partitions and filesystems on %s (%s) -- a format, not a secure erase", dev, d.ID()), Allowed: len(p.Refusals) == 0},
		)
	case OpInstall:
		p.Writes = true
		p.Steps = append(p.Steps,
			PlannedStep{Kind: "wipe", Detail: fmt.Sprintf("first provisioning: destroy %s (%s) -- a format, not a secure erase", dev, d.ID()), Allowed: len(p.Refusals) == 0},
			PlannedStep{Kind: "install", Detail: fmt.Sprintf("sunflake-install run on %s for host %s", dev, orDefault(p.Run.Host, "tower-amd")), Allowed: len(p.Refusals) == 0},
			PlannedStep{Kind: "boot-check", Detail: "boot the installed disk from its own entry, with no installer medium", Allowed: len(p.Refusals) == 0},
		)
	}
}

// finish sets Allowed from the refusals.
func (p *RunPlan) finish() {
	p.Allowed = len(p.Refusals) == 0
	for i := range p.Steps {
		if p.Steps[i].Reason != "" {
			p.Steps[i].Allowed = false
		}
	}
}

// roleLine is the role with what the disk holds, for the inventory line.
func roleLine(d Disk) string {
	line := string(d.Role)
	if len(d.Mounts) > 0 {
		line += " mounted=" + strings.Join(d.Mounts, ",")
	}
	if len(d.ChildTypes) > 0 {
		line += " children=" + strings.Join(d.ChildTypes, ",")
	}
	return line
}

// RenderPlan is the dry-run transcript: the inventory, every step with
// ALLOWED or REFUSED, and the refusals at the end.
func RenderPlan(p RunPlan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "hardware run dry-run: op=%s\n", p.Op)
	if p.Writes {
		b.WriteString("This plan changes a disk. Nothing below has been run.\n")
	} else {
		b.WriteString("This plan changes no disk. Nothing below has been run.\n")
	}
	b.WriteString("\n")
	for _, s := range p.Steps {
		mark := "ALLOWED "
		if !s.Allowed {
			mark = "REFUSED "
		}
		fmt.Fprintf(&b, "  [%s] %-16s %s\n", strings.TrimSpace(mark), s.Kind, s.Detail)
		if s.Reason != "" {
			fmt.Fprintf(&b, "            -> %s\n", s.Reason)
		}
	}
	if len(p.Refusals) > 0 {
		b.WriteString("\nRefused, nothing would run:\n")
		for _, r := range p.Refusals {
			fmt.Fprintf(&b, "  - %s\n", r)
		}
		b.WriteString("\nThe destructive format is a wipe of the disk, not a secure erase.\n")
	} else {
		b.WriteString("\nAllowed: every step above would run.\n")
	}
	return b.String()
}
