package hwlab

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// safeDeviceName is what a LUKS device name may be: it becomes a file name
// in the artifact directory.
var safeDeviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// doRecordPrompt folds a captured serial transcript into a run record: the
// prompt timing, and the transcript itself as an artifact -- but only when
// the secret scan finds nothing. A transcript with a passphrase in it is
// refused and not copied anywhere.
//
// The passphrases to scan for are never given on the command line (argv is
// world-readable in /proc): they are read from the run's throwaway secrets
// file, <state>/<run-id>.secrets (0600, one passphrase per line), when one
// exists.
func doRecordPrompt(stdout, stderr io.Writer, paths Paths, f flags) int {
	if f.run == "" || f.device == "" || f.transcript == "" {
		fmt.Fprintln(stderr, "sunflake-hwlab: record-prompt needs --run, --device and --transcript")
		return 2
	}
	if !safeDeviceName.MatchString(f.device) {
		fmt.Fprintf(stderr, "sunflake-hwlab: device %q is not a plain name\n", f.device)
		return 2
	}
	run, err := LoadRun(RunPath(paths.StateDir, f.run))
	if err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	secrets, err := readSecrets(SecretsPath(paths.StateDir, f.run))
	if err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	data, err := os.ReadFile(f.transcript)
	if err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	rec := ParsePromptLog(string(data), f.device)
	run.Prompt = &rec

	// The transcript is evidence; keep it only if it is safe.
	if reasons := ScanBytes(data, secrets); len(reasons) > 0 {
		fmt.Fprintf(stderr, "sunflake-hwlab: refused to keep %s:\n", f.transcript)
		for _, r := range reasons {
			fmt.Fprintf(stderr, "  - %s\n", r)
		}
		run.Stage(StageInstall, "refused", "the console transcript was not kept: it holds a secret")
		if err := run.Save(paths.StateDir); err != nil {
			fmt.Fprintln(stderr, "sunflake-hwlab:", err)
			return 1
		}
		return 1
	}
	dir := filepath.Join(paths.StateDir, "runs", run.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	kept := filepath.Join(dir, filepath.Base(f.transcript))
	if err := os.WriteFile(kept, data, 0o600); err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	if err := run.Save(paths.StateDir); err != nil {
		fmt.Fprintln(stderr, "sunflake-hwlab:", err)
		return 1
	}
	fmt.Fprintf(stdout, "run %s: prompt for %s %+v\nkept %s\n", run.ID, f.device, rec, kept)
	return 0
}

// SecretsPath is the run's throwaway secrets file: 0600, under the state
// dir, removed when the run ends. It is never the repository, never a log.
func SecretsPath(stateDir, runID string) string {
	return filepath.Join(stateDir, runID+".secrets")
}

// readSecrets reads the passphrases to scan for, one per line. A missing file
// is no secrets, not an error; a file that others can read is.
func readSecrets(path string) ([]string, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s is mode %04o; a secrets file must be 0600", path, info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out, nil
}
