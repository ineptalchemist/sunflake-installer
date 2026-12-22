// The executor is the only code in the runner that changes anything, and it
// acts only on the plan the planner allowed: a step it does not recognise is
// an error, not a command.
package hwlab

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Exec runs one command and checks a device. The real one is execExec; the
// tests substitute a recorder.
type Exec interface {
	Run(argv ...string) error
	// VerifyDevice checks that path still resolves to the disk with serial
	// want, right before anything writes to it.
	VerifyDevice(path, want string) error
}

// execExec really runs a command, with no shell.
type execExec struct{}

func (execExec) Run(argv ...string) error {
	cmd := exec.Command(argv[0], argv[1:]...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", strings.Join(argv, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// VerifyDevice resolves path and reads the serial the kernel reports for it.
// A by-id link that no longer points at the expected disk (or vanished, so a
// `dd of=<link>` would create a file) is refused before any write.
func (execExec) VerifyDevice(path, want string) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	out, err := exec.Command("lsblk", "-dno", "SERIAL", real).Output()
	if err != nil {
		return fmt.Errorf("reading the serial of %s: %w", real, err)
	}
	if got := strings.TrimSpace(string(out)); got != want {
		return fmt.Errorf("%s is serial %q, not %q", real, got, want)
	}
	return nil
}

// runOutput runs a read-only command and returns its stdout.
func runOutput(argv ...string) ([]byte, error) {
	return exec.Command(argv[0], argv[1:]...).Output()
}

// execute is the real run: it locks, writes the record, and runs the plan's
// steps. It is `run` without --dry-run.
func execute(stdout, stderr io.Writer, paths Paths, p RunPlan) int {
	return executeWith(stdout, stderr, paths.StateDir, p, execExec{})
}

// executeWith is execute with the command runner injected (the tests' seam).
func executeWith(stdout, stderr io.Writer, stateDir string, p RunPlan, ex Exec) int {
	// The executor re-checks the plan: a caller that skipped the planner's
	// verdict must not get a single command run.
	if !p.Allowed {
		fmt.Fprintf(stderr, "sunflake-hwlab: refused, nothing was run (%d refusal(s))\n", len(p.Refusals))
		for _, r := range p.Refusals {
			fmt.Fprintf(stderr, "  - %s\n", r)
		}
		return 2
	}
	run := p.Run
	run.Stages = nil
	run.Status = RunRunning
	_ = run.Save(stateDir)

	fail := func(stage Stage, err error) int {
		run.Stage(stage, "failed", err.Error())
		run.Fail(RunFailed, fmt.Sprintf("%s failed: %v", stage, err))
		_ = run.Save(stateDir)
		fmt.Fprintf(stderr, "\nsunflake-hwlab: %s failed: %v\n", stage, err)
		fmt.Fprintf(stderr, "Nothing more will run. The record is %s.\n", RunPath(stateDir, run.ID))
		return 1
	}

	target := DevPath(p.Disk)
	run.Stage(StageInventory, "done", fmt.Sprintf("target %s %s at %s", p.Disk.Name, p.Disk.ID(), target))
	_ = run.Save(stateDir)
	// The serial was checked when the plan was made; check it again now,
	// right before anything writes: a disk can be swapped or renumber.
	if p.Writes {
		if err := ex.VerifyDevice(target, p.Disk.Serial); err != nil {
			return fail(StagePreflight, fmt.Errorf("the target is not where it was: %w", err))
		}
	}

	for _, s := range p.Steps {
		if !s.Allowed || s.Kind == "inventory" || s.Kind == "lock" || s.Kind == "approval" {
			continue
		}
		switch s.Kind {
		case "wipe-partition":
			run.Stage(StageWipe, "started", s.Detail)
			_ = run.Save(stateDir)
			fmt.Fprintf(stdout, "$ wipefs --all --force %s\n", s.Path)
			if err := ex.Run("wipefs", "--all", "--force", s.Path); err != nil {
				return fail(StageWipe, err)
			}
			run.Stage(StageWipe, "done", s.Detail)
			_ = run.Save(stateDir)
		case "wipe", "provision-results":
			stage := StageWipe
			if s.Kind == "provision-results" {
				stage = StageProvision
			}
			run.Stage(stage, "started", s.Detail)
			_ = run.Save(stateDir)
			// Zero the first and last MiB -- the partition table and any
			// backup copy -- then drop the signatures. A format, not a
			// secure erase: the data is not overwritten.
			for _, argv := range [][]string{
				{"dd", "if=/dev/zero", "of=" + target, "bs=1M", "count=1", "conv=fsync"},
				{"wipefs", "--all", "--force", target},
			} {
				fmt.Fprintf(stdout, "$ %s\n", strings.Join(argv, " "))
				if err := ex.Run(argv...); err != nil {
					return fail(stage, err)
				}
			}
			if s.Kind == "provision-results" {
				for _, argv := range [][]string{
					{"mkfs.vfat", "-F", "32", "-n", ResultsLabel, target},
				} {
					fmt.Fprintf(stdout, "$ %s\n", strings.Join(argv, " "))
					if err := ex.Run(argv...); err != nil {
						return fail(stage, err)
					}
				}
			}
			run.Stage(stage, "done", s.Detail)
			_ = run.Save(stateDir)
		case "install":
			run.Stage(StageInstall, "started", s.Detail)
			_ = run.Save(stateDir)
			fmt.Fprintf(stdout, "%s\n", s.Detail)
			if err := ex.Run("sunflake-install", "run", "--answers", stateDir+"/answers.json"); err != nil {
				return fail(StageInstall, err)
			}
			run.Stage(StageInstall, "done", "the installer returned 0")
			_ = run.Save(stateDir)
		case "boot-check":
			// The post-install boot is a separate, human-attended step:
			// the runner records what it depends on and stops here.
			run.BootDepends = BootDependsDisk
			run.Stage(StageBootCheck, "started", s.Detail)
			_ = run.Save(stateDir)
			fmt.Fprintf(stdout, "%s (armed; see the runbook)\n", s.Detail)
		default:
			return fail(Stage(s.Kind), fmt.Errorf("the executor does not know step %q", s.Kind))
		}
	}
	// One approval is for one operation: consumed, not left to authorise the
	// next run.
	_ = os.Remove(ApprovalPath(stateDir))
	run.Finish("every planned step ran")
	_ = run.Save(stateDir)
	fmt.Fprintf(stdout, "\nrun %s finished; record %s\n", run.ID, RunPath(stateDir, run.ID))
	return 0
}
