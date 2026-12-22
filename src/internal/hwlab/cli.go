package hwlab

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"sunflake/installer/internal/lsblk"
)

// Paths are the runner's fixed locations. They are fields so the tests can
// point them at a temp directory.
type Paths struct {
	StateDir string // /var/lib/sunflake-hwlab, 0700, on the running system
	// InstallerLabel is the by-label link to the installer medium.
	InstallerLabel string
	// EfiVars is the firmware's variable directory.
	EfiVars string
	// ResultsMount is where the results filesystem on the scratch disk is
	// mounted on the running system.
	ResultsMount string
	// ByIDDir is /dev/disk/by-id (the serial links).
	ByIDDir string
	// Probe, when set, replaces the real machine probe (the tests' seam).
	Probe func() (Machine, error)
}

// DefaultPaths is what a run on tower-amd-plain uses.
func DefaultPaths() Paths {
	return Paths{
		StateDir:       "/var/lib/sunflake-hwlab",
		InstallerLabel: "/dev/disk/by-label/sunflake-installer",
		EfiVars:        "/sys/firmware/efi/efivars",
		ResultsMount:   "/mnt/sunflake-hwlab",
		ByIDDir:        "/dev/disk/by-id",
	}
}

// Output is what a run prints and returns.
type Output struct {
	Exit  int
	RunID string
	Text  string
}

// Main is the whole command line: `sunflake-hwlab <op> [flags]`. ops that
// change something go through the lock and the approval; inventory, dry-run
// and status are read-only and change nothing.
func Main(args []string, stdout, stderr io.Writer, paths Paths) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, Usage)
		return 2
	}
	op := args[0]
	flags, err := parseFlags(args[1:])
	if err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 2
	}
	state := paths.StateDir
	if flags.stateDir != "" {
		state = flags.stateDir
	}
	paths.StateDir = state

	switch op {
	case "inventory":
		return doInventory(stdout, stderr, paths, flags)
	case "status":
		return doStatus(stdout, stderr, paths)
	case "run":
		return doRun(stdout, stderr, paths, flags)
	case "arm-boot":
		return doArmBoot(stdout, stderr, paths, flags)
	case "approve":
		return doApprove(stdout, stderr, paths, flags)
	case "boot-check":
		return doBootCheck(stdout, stderr, paths)
	case "record-prompt":
		return doRecordPrompt(stdout, stderr, paths, flags)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, Usage)
		return 0
	}
	fmt.Fprintf(stderr, "sunflake-hwlab: unknown command %q\n\n%s", op, Usage)
	return 2
}

// Usage is the command line's help.
const Usage = `sunflake-hwlab -- the guarded hardware runner for the LUKS lab

Usage:
  sunflake-hwlab inventory              read-only: every disk by serial and role
  sunflake-hwlab status                 read-only: the lock holder and recent runs
  sunflake-hwlab run [--dry-run] [--op OP] [--serial S] [--commit C] [--iso H]
                                       run (or with --dry-run only show) one fixed operation:
                                       provision-results, wipe-target, install
  sunflake-hwlab arm-boot --entry NNNN  arm BootNext for one boot into the test image
  sunflake-hwlab approve --op OP --serial S --commit C --iso H
                                       a human records an approval for one operation
  sunflake-hwlab boot-check             after a reboot: did the run's boot happen?

The runner is the only thing allowed to touch a disk. It acts only on
/dev/sda (serial ZFL22EVQ) and /dev/sdb (serial PNY061822391501054BE), and
never on /dev/sdc (the running system, serial 1919E18013E5) or the USB.

Exit status: 0 done, 1 a step failed, 2 refused (nothing was changed).
`

// flags is the small flag set the commands share. It is parsed by hand
// because the standard flag package does not do repeated options well and
// the runner wants no ambiguity about what it accepted.
type flags struct {
	stateDir   string
	dryRun     bool
	op         string
	serial     string
	commit     string
	iso        string
	entry      string
	test       string
	host       string
	run        string
	device     string
	transcript string
}

func parseFlags(args []string) (flags, error) {
	var f flags
	for i := 0; i < len(args); i++ {
		name := args[i]
		value := ""
		if k, v, ok := strings.Cut(name, "="); ok {
			name, value = k, v
		} else if name != "--dry-run" {
			if i+1 >= len(args) {
				return f, fmt.Errorf("%s needs a value", name)
			}
			i++
			value = args[i]
		}
		switch name {
		case "--dry-run":
			f.dryRun = true
		case "--state-dir":
			f.stateDir = value
		case "--op":
			f.op = value
		case "--serial":
			f.serial = value
		case "--commit":
			f.commit = value
		case "--iso":
			f.iso = value
		case "--entry":
			f.entry = value
		case "--test":
			f.test = value
		case "--host":
			f.host = value
		case "--run":
			f.run = value
		case "--device":
			f.device = value
		case "--transcript":
			f.transcript = value
		default:
			return f, fmt.Errorf("unknown flag %q", name)
		}
	}
	return f, nil
}

// Probe is the read-only look at the machine: the lsblk listing, the
// installer disk, the by-id links and the firmware's boot entries. The
// tests replace it through Paths.Probe.
func realProbe(paths Paths) (Machine, error) {
	out, err := runOutput("lsblk", "--json", "-b", "-o", "NAME,SIZE,MODEL,SERIAL,WWN,TRAN,TYPE,FSTYPE,MOUNTPOINTS,ROTA")
	if err != nil {
		return Machine{}, fmt.Errorf("listing disks: %w", err)
	}
	disks, err := lsblk.ParseDisks(out)
	if err != nil {
		return Machine{}, err
	}
	installer := ""
	if real, err := filepath.EvalSymlinks(paths.InstallerLabel); err == nil {
		if parent, err := runOutput("lsblk", "-no", "PKNAME", real); err == nil {
			installer = lsblk.ParseName(parent)
		}
		if installer == "" {
			installer = filepath.Base(real)
		}
	}
	byID := map[string][]string{}
	_ = filepath.WalkDir(paths.ByIDDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil
		}
		name := filepath.Base(real)
		byID[name] = append(byID[name], path)
		return nil
	})
	for name := range byID {
		sort.Strings(byID[name])
	}
	m := Machine{Inventory: Inventory(disks, installer, byID), StateDir: paths.StateDir}
	if entries, err := ReadBootEntries(paths.EfiVars); err == nil {
		m.UEFI.Entries = entries
	} else {
		m.UEFI.Err = err.Error()
	}
	if order, current, next, err := ReadBootVars(paths.EfiVars); err == nil {
		m.UEFI.Order, m.UEFI.Current, m.UEFI.Next = order, current, next
	}
	return m, nil
}

// probe is the machine probe a command uses: the real one, or the test's.
func probe(paths Paths) (Machine, error) {
	if paths.Probe != nil {
		return paths.Probe()
	}
	return realProbe(paths)
}

// doInventory prints the mapping by serial and stops. Read-only.
func doInventory(stdout, stderr io.Writer, paths Paths, f flags) int {
	m, err := probe(paths)
	if err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	m.StateDir = paths.StateDir
	p := Plan(m, Request{Op: "inventory"})
	fmt.Fprint(stdout, RenderInventory(m))
	return exitFor(p, stdout)
}

// RenderInventory is the inventory table: every disk by serial, its role and
// what is on it, and the firmware's boot entries.
func RenderInventory(m Machine) string {
	var b strings.Builder
	b.WriteString("disks (identity is the serial; /dev/sdX is only a label):\n")
	for _, d := range m.Inventory {
		fmt.Fprintf(&b, "  %-5s %-8s %-58s %-32s %s\n", d.Name, roleString(d), d.ID(), orDefault(d.Model, "?"), lsblk.GiB(d.Size))
		if len(d.ByID) > 0 {
			fmt.Fprintf(&b, "        links: %s\n", strings.Join(d.ByID, " "))
		}
		if len(d.Mounts) > 0 || len(d.ChildTypes) > 0 {
			fmt.Fprintf(&b, "        on it: mounts=%v children=%v\n", d.Mounts, d.ChildTypes)
		}
	}
	if len(m.UEFI.Entries) > 0 || m.UEFI.Order != "" {
		b.WriteString("\nUEFI boot:\n")
		fmt.Fprintf(&b, "  order=%s current=%s next=%s\n", m.UEFI.Order, m.UEFI.Current, orDefault(m.UEFI.Next, "-"))
		for _, e := range m.UEFI.Entries {
			active := "inactive"
			if e.Active {
				active = "active"
			}
			fmt.Fprintf(&b, "  %s %-14s %s %s\n", e.Number, active, e.Description, e.Path)
		}
	}
	if m.UEFI.Err != "" {
		fmt.Fprintf(&b, "\nUEFI boot: unreadable (%s)\n", m.UEFI.Err)
	}
	return b.String()
}

func roleString(d Disk) string {
	if d.Role == RoleForeign {
		return "foreign"
	}
	return string(d.Role)
}

// doStatus prints the lock holder and the recent run records. Read-only.
func doStatus(stdout, stderr io.Writer, paths Paths) int {
	if holder, err := os.ReadFile(HolderPath(paths.StateDir)); err == nil {
		fmt.Fprintf(stdout, "lock holder:\n%s", indent(string(holder)))
	} else {
		fmt.Fprintf(stdout, "lock holder: none (no record at %s)\n", HolderPath(paths.StateDir))
	}
	runs, err := listRuns(paths.StateDir)
	if err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	if len(runs) == 0 {
		fmt.Fprintf(stdout, "no runs recorded under %s\n", filepath.Join(paths.StateDir, "runs"))
		return 0
	}
	fmt.Fprintf(stdout, "%d run(s), oldest first:\n", len(runs))
	for _, r := range runs {
		fmt.Fprintf(stdout, "  %-40s %-8s %-16s target=%s commit=%s\n", r.ID, r.Status, r.Host, orDefault(r.TargetSerial, "-"), shortCommit(r.Commit))
	}
	return 0
}

// listRuns reads every run record, oldest first (the ids sort by time).
func listRuns(stateDir string) ([]*Run, error) {
	dir := filepath.Join(stateDir, "runs")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []*Run
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		r, err := LoadRun(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		runs = append(runs, r)
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].ID < runs[j].ID })
	return runs, nil
}

// doApprove records a human approval for one operation. It is the one command
// a human runs deliberately; it refuses to overwrite a live approval.
func doApprove(stdout, stderr io.Writer, paths Paths, f flags) int {
	kind, ok := KnownOp(f.op)
	if !ok || f.serial == "" || f.commit == "" || f.iso == "" {
		fmt.Fprintln(stderr, "sunflake-hwlab: approve needs --op, --serial, --commit and --iso")
		return 2
	}
	o := Operation{Kind: kind, TargetSerial: f.serial, Commit: f.commit, ISO: f.iso}
	// The approval is a human act: reading it from a terminal, not from a
	// worker's pipe, is the point. Confirm the exact text.
	fmt.Fprintf(stderr, "Record an approval for:\n  %s\non the machine that will run it? Type `approve %s` to confirm: ", o, o)
	var line string
	if _, err := fmt.Scanln(&line); err != nil || line != "approve" {
		fmt.Fprintln(stderr, "\nnot confirmed; no approval was recorded")
		return 2
	}
	path := ApprovalPath(paths.StateDir)
	if err := os.MkdirAll(paths.StateDir, 0o700); err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	if old, err := os.ReadFile(path); err == nil {
		fmt.Fprintf(stderr, "an approval is already recorded (%s); run it or remove it first\n", strings.TrimSpace(string(old)))
		return 2
	}
	if err := os.WriteFile(path, []byte("approve "+o.String()+"\n"), 0o600); err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	_ = os.Chmod(path, 0o600)
	fmt.Fprintf(stdout, "recorded %s\n", path)
	return 0
}

// doRun is `run`: the plan, the lock, the approval, and (unless --dry-run)
// the steps.
func doRun(stdout, stderr io.Writer, paths Paths, f flags) int {
	kind := f.op
	if kind == "" {
		kind = string(OpWipe)
	}
	m, err := probe(paths)
	if err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	m.StateDir = paths.StateDir
	req := Request{Op: kind, TargetSerial: f.serial, Commit: f.commit, ISO: f.iso, Host: orDefault(f.host, "tower-amd"), Test: f.test}
	if req.Host == "" {
		req.Host = "tower-amd"
	}
	p := Plan(m, req)
	fmt.Fprint(stdout, RenderPlan(p))
	if !p.Allowed {
		return 2
	}
	if f.dryRun {
		return 0
	}
	// A real run: lock, re-plan under the lock (the machine may have
	// changed), then act.
	lock, err := AcquireLock(paths.StateDir, p.Run.ID)
	if err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 2
	}
	defer lock.Release()
	if fresh, err := probe(paths); err == nil {
		fresh.StateDir = paths.StateDir
		m = fresh
	}
	p = Plan(m, req)
	if !p.Allowed {
		fmt.Fprint(stdout, RenderPlan(p))
		return 2
	}
	return execute(stdout, stderr, paths, p)
}

// doArmBoot arms BootNext for one boot into an existing entry.
func doArmBoot(stdout, stderr io.Writer, paths Paths, f flags) int {
	m, err := probe(paths)
	if err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	m.StateDir = paths.StateDir
	p := Plan(m, Request{Op: string(OpArmBoot), ArmEntry: f.entry, Commit: f.commit, ISO: f.iso, Host: f.host})
	fmt.Fprint(stdout, RenderPlan(p))
	if !p.Allowed {
		return 2
	}
	lock, err := AcquireLock(paths.StateDir, p.Run.ID)
	if err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 2
	}
	defer lock.Release()
	if err := ArmOneShot(paths.EfiVars, f.entry); err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	fmt.Fprintf(stdout, "armed BootNext=%s; the next boot is the test image once\n", f.entry)
	return 0
}

// doBootCheck reports whether the boot that just happened is the one a run
// armed: it compares this boot's id with the record's.
func doBootCheck(stdout, stderr io.Writer, paths Paths) int {
	runs, err := listRuns(paths.StateDir)
	if err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	this := bootID()
	for i := len(runs) - 1; i >= 0; i-- {
		r := runs[i]
		if r.BootID != "" && r.BootID == this {
			fmt.Fprintf(stdout, "boot %s is run %s's boot (status %s)\n", this, r.ID, r.Status)
			return 0
		}
	}
	fmt.Fprintf(stdout, "boot %s is not any recorded run's boot: the run did not start here\n", this)
	return 1
}

// exitFor maps a read-only plan to an exit status.
func exitFor(p RunPlan, stdout io.Writer) int {
	if len(p.Refusals) == 0 {
		return 0
	}
	for _, r := range p.Refusals {
		fmt.Fprintf(stdout, "refused: %s\n", r)
	}
	return 2
}

func indent(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := range lines {
		lines[i] = "  " + lines[i]
	}
	return strings.Join(lines, "\n") + "\n"
}

func shortCommit(c string) string {
	if len(c) > 7 {
		return c[:7]
	}
	return orDefault(c, "-")
}
