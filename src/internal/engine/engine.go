// Package engine installs sunflake from an answers file, with no prompts.
//
// The engine is the whole non-interactive half of sunflake-install: a
// pre-flight that refuses (exit 2) before anything is written, then ten
// steps that run the runbook's commands. Every line it prints and every
// child's output goes to /run/sunflake/install.log and to the terminal.
// Secrets (LUKS passphrases, account passwords) are only ever written to
// 0600 files under /run/sunflake or piped to a process on stdin; they never
// appear in argv, the environment, the log or the dry-run.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"sunflake/installer/internal/answers"
	"sunflake/installer/internal/hosts"
)

// Version is the program's version; keep it equal to the one in _package.nix.
const Version = "0.3.0"

// Paths are the fixed locations the engine uses. They are fields rather than
// constants so tests can point the state directory somewhere harmless.
type Paths struct {
	StateDir string // /run/sunflake, 0700, tmpfs
	LogFile  string // /run/sunflake/install.log
	FlakeDir string // the writable copy of the repository
	DiskNix  string // the disko wrapper call
	DoneFile string // exists once an install finished
	UEFIDir  string // /sys/firmware/efi
	IsoRoot  string // the repository on the medium
	IsoRepos string // the private inputs on the medium
	// InstallerLabel is the by-label link to the installer medium.
	InstallerLabel string
	// WrapperPath is _disko-wrapper.nix on the medium, staged by the ISO
	// outside the sunflake tree.
	WrapperPath string
	// Target is the mounted system, /mnt.
	Target        string
	PasswordsFile string
	PasswordsDir  string
	// HomeMarker holds the target store path of the prebuilt base desktop
	// Home Manager generation; the first-boot service activates it and
	// removes it.
	HomeMarker   string
	RepoTarget   string // the repository copied for `user`
	ProfilesLink string // /mnt/nix/var/nix/profiles/system
	AnswersFile  string // where the TUI leaves the answers for the engine
}

// DefaultPaths is what the installer ISO uses.
func DefaultPaths() Paths {
	state := "/run/sunflake"
	iso := "/iso/sunflake"
	return Paths{
		StateDir: state,
		LogFile:  state + "/install.log",
		FlakeDir: state + "/flake",
		DiskNix:  state + "/disk.nix",
		DoneFile: state + "/done",
		UEFIDir:  "/sys/firmware/efi",
		IsoRoot:  iso,
		// The rig sources and the installer's own files sit next to the
		// sunflake tree on the medium, not inside it.
		IsoRepos:       "/iso/repos",
		InstallerLabel: "/dev/disk/by-label/sunflake-installer",
		WrapperPath:    "/iso/installer/disko-wrapper.nix",
		Target:         "/mnt",
		PasswordsFile:  "/mnt/var/lib/sunflake/initial-passwords",
		PasswordsDir:   "/mnt/var/lib/sunflake",
		HomeMarker:     "/mnt/var/lib/sunflake/home-activation",
		RepoTarget:     "/mnt/home/user/Projects/sunflake",
		ProfilesLink:   "/mnt/nix/var/nix/profiles/system",
		AnswersFile:    state + "/answers.json",
	}
}

// RefusedError is a pre-flight refusal: nothing was written; exit 2.
type RefusedError struct{ Reasons []string }

func (e *RefusedError) Error() string {
	return "pre-flight refused: " + strings.Join(e.Reasons, "; ")
}

// StepError is a failed install step: the machine may be partly installed;
// exit 1.
type StepError struct {
	Step  string
	Index int
	Err   error
}

func (e *StepError) Error() string {
	return fmt.Sprintf("step %d, %s: %v", e.Index, e.Step, e.Err)
}

// ExitCode is the process exit status for an error from Run.
func ExitCode(err error) int {
	var refused *RefusedError
	var step *StepError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &refused):
		return 2
	case errors.As(err, &step):
		return 1
	}
	return 1
}

// Event is one progress report from Run, for a UI that shows the install
// step by step. Kind is "start" before a step's first action, "done" after
// its last, and "fail" when one of its actions returns an error (Err).
type Event struct {
	Index int    // 0-based step index
	Total int    // len(steps)
	Title string // the step's one-line description
	Kind  string // "start", "done", or "fail"
	Err   error  // set when Kind == "fail"
}

// The Event kinds.
const (
	EventStart = "start"
	EventDone  = "done"
	EventFail  = "fail"
)

// Options configure a run.
type Options struct {
	AnswersPath string
	DryRun      bool
	Table       *hosts.Table
	Paths       Paths // a zero StateDir means DefaultPaths
	Stdout      io.Writer
	// Runner runs the commands; nil means exec. Tests substitute a fake.
	Runner Runner
	// Inspect and ProbeNetwork let a test skip the machine.
	Inspect      func(ctx context.Context, disk string) (DiskProbe, error)
	ProbeNetwork func(ctx context.Context) NetResult
	// Exists answers "is this path there"; nil means os.Stat.
	Exists func(path string) bool
	// WholeDisk reports whether the device path is a whole disk on this
	// machine (see lookDisk); nil looks at /dev and /sys/block.
	WholeDisk func(disk string) (dev, sysBlock bool)
	// Progress, when set, is called from Run's goroutine with each step's
	// start, done, or failure. It must not block: a UI forwards the event
	// to its own loop. Run never calls it concurrently, and a nil Progress
	// is a plain install with no reports.
	Progress func(Event)
}

// Run is `sunflake-install run`: the pre-flight, the network probe and,
// unless DryRun, the install. The returned error is a *RefusedError (exit
// 2) or a *StepError (exit 1); the reasons are already in the log and on
// the terminal when it returns.
func Run(ctx context.Context, opts Options) error {
	if opts.Table == nil {
		return fmt.Errorf("no host table: build with -X main.hostsPath")
	}
	p := opts.Paths
	if p.StateDir == "" {
		p = DefaultPaths()
	}
	exists := opts.Exists
	if exists == nil {
		exists = func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		}
	}
	// preflight takes its hooks from opts again, so the default has to be
	// there too, not only in this local.
	opts.Exists = exists

	if err := os.MkdirAll(p.StateDir, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", p.StateDir, err)
	}
	_ = os.Chmod(p.StateDir, 0o700)
	log, err := NewLogger(p.LogFile, opts.Stdout)
	if err != nil {
		return fmt.Errorf("opening %s: %w", p.LogFile, err)
	}
	defer log.Close()
	runner := opts.Runner
	if runner == nil {
		runner = newExecRunner(log)
	}
	inspect := opts.Inspect
	if inspect == nil {
		inspect = func(ctx context.Context, disk string) (DiskProbe, error) {
			return Inspect(ctx, runner, p.InstallerLabel, disk)
		}
	}
	opts.Inspect = inspect
	probeNet := opts.ProbeNetwork
	if probeNet == nil {
		probeNet = func(ctx context.Context) NetResult { return ProbeNetwork(ctx, CacheURL) }
	}

	a, err := answers.Load(opts.AnswersPath)
	if err != nil {
		return refuse(log, []string{err.Error()})
	}
	log.Printf("sunflake-install %s: host=%s disk=%s dry-run=%t", Version, a.Host, a.Disk, opts.DryRun)
	if info, err := os.Stat(opts.AnswersPath); err == nil && answers.InsecureMode(info.Mode()) {
		log.Printf("warning: %s is mode %04o; it holds secrets and should be 0600", opts.AnswersPath, info.Mode().Perm())
	}
	// The answers are in memory from here on; a stale `done` from an earlier
	// run would stop the login shell from offering the installer again.
	_ = os.Remove(p.DoneFile)

	reasons := preflight(ctx, a, opts.Table, p, opts)
	if len(reasons) > 0 {
		return refuse(log, reasons)
	}
	host, _ := opts.Table.Host(a.Host)

	net := probeNet(ctx)
	steps := Plan(a, host, opts.Table, p)
	if opts.DryRun {
		log.Printf("%s", Render(steps, net, true))
		return nil
	}
	if !net.OK {
		return refuse(log, []string{net.String(), NetworkHelp})
	}

	e := &env{runner: runner, log: log, paths: p, a: a, host: host, table: opts.Table}
	report := func(i int, s Step, kind string, err error) {
		if opts.Progress == nil {
			return
		}
		opts.Progress(Event{Index: i, Total: len(steps), Title: s.Name, Kind: kind, Err: err})
	}
	for i, s := range steps {
		log.Printf("\n==> [%d/%d] %s", i+1, len(steps), s.Name)
		report(i, s, EventStart, nil)
		if s.Name == stepNetwork {
			log.Printf("%s", net)
			report(i, s, EventDone, nil)
			continue
		}
		for _, act := range s.actions {
			if err := act.do(ctx, e); err != nil {
				log.Printf("\nStep %d (%s) failed: %v", i+1, s.Name, err)
				log.Printf("Nothing more will run; the disk may be partitioned. The full log is %s.", p.LogFile)
				report(i, s, EventFail, err)
				return &StepError{Step: s.Name, Index: i + 1, Err: err}
			}
		}
		report(i, s, EventDone, nil)
	}
	return nil
}

// preflight runs every check and returns all the refusals, or nil.
func preflight(ctx context.Context, a answers.Answers, table *hosts.Table, p Paths, opts Options) []string {
	exists := opts.Exists
	wholeDisk := opts.WholeDisk
	if wholeDisk == nil {
		wholeDisk = func(disk string) (bool, bool) { return lookDisk(a, exists) }
	}
	reasons := answers.Validate(a, table)
	host, _ := table.Host(a.Host)
	if host == nil {
		return reasons
	}
	reasons = append(reasons, CheckEnvironment(lookEnvironment(p, host, table, exists), host)...)
	if len(reasons) > 0 {
		return reasons
	}
	if !plainDevice(a.Disk) {
		return append(reasons, CheckDisk(a, host, DiskProbe{}, false, false)...)
	}
	probe, err := opts.Inspect(ctx, a.Disk)
	if err != nil {
		return append(reasons, fmt.Sprintf("checking disk %s: %v", a.Disk, err))
	}
	dev, sysBlock := wholeDisk(a.Disk)
	return append(reasons, CheckDisk(a, host, probe, dev, sysBlock)...)
}

// refuse prints the reasons and returns the exit-2 error.
func refuse(log *Logger, reasons []string) error {
	log.Printf("\nPre-flight refused. Nothing was changed.")
	for _, r := range reasons {
		log.Printf("  - %s", r)
	}
	return &RefusedError{Reasons: reasons}
}

// env is what the steps run with.
type env struct {
	runner Runner
	log    *Logger
	paths  Paths
	a      answers.Answers
	host   *hosts.Host
	table  *hosts.Table
}
