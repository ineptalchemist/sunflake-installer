package hwlab

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Stage is one phase of a run, recorded with its time so a slow or stuck
// phase is visible afterwards.
type Stage string

// The stages a run goes through, in order.
const (
	StageInventory Stage = "inventory"
	StagePreflight Stage = "preflight"
	StageLock      Stage = "lock"
	StageProvision Stage = "provision-results"
	StageWipe      Stage = "wipe"
	StageInstall   Stage = "install"
	StageArmBoot   Stage = "arm-boot"
	StageBootCheck Stage = "boot-check"
)

// StageRecord is one stage's outcome.
type StageRecord struct {
	Stage  Stage  `json:"stage"`
	Status string `json:"status"` // "started", "done", "failed", "skipped", "refused"
	At     string `json:"at"`     // RFC3339
	Detail string `json:"detail,omitempty"`
}

// BootDepends says what a run's next boot relies on.
type BootDepends string

// The boot dependencies a run can record.
const (
	// BootDependsInstaller: the next boot must be from the installer medium
	// (the ISO menu or the USB entry) -- for the first boot of an install.
	BootDependsInstaller BootDepends = "installer-medium"
	// BootDependsOneShot: the next boot is armed as a one-shot UEFI entry.
	BootDependsOneShot BootDepends = "oneshot-entry"
	// BootDependsDisk: the next boot is the installed disk's own entry,
	// with no installer medium in the machine -- the check that matters.
	BootDependsDisk BootDepends = "installed-disk"
)

// RunStatus is how a run ended.
type RunStatus string

// The run's terminal states.
const (
	RunRunning   RunStatus = "running"
	RunDone      RunStatus = "done"
	RunFailed    RunStatus = "failed"
	RunRefused   RunStatus = "refused"
	RunAbandoned RunStatus = "abandoned"
)

// Run is one hardware run's durable record: what was run, on which disks
// (by serial), from which build, and how each stage went. It never holds a
// passphrase or a key.
type Run struct {
	ID           string    `json:"id"`
	Host         string    `json:"host"`
	Test         string    `json:"test"`
	Status       RunStatus `json:"status"`
	Started      string    `json:"started"`
	Finished     string    `json:"finished,omitempty"`
	BootID       string    `json:"bootId"` // /proc/sys/kernel/random/boot_id of the starting boot
	Commit       string    `json:"commit,omitempty"`
	ISO          string    `json:"iso,omitempty"`
	ISOStorePath string    `json:"isoStorePath,omitempty"`

	// The disks, by stable identity, with the kernel name only as a label.
	TargetSerial  string `json:"targetSerial"`
	TargetModel   string `json:"targetModel,omitempty"`
	TargetPath    string `json:"targetPath,omitempty"`
	ScratchSerial string `json:"scratchSerial,omitempty"`
	ScratchPath   string `json:"scratchPath,omitempty"`
	SystemSerial  string `json:"systemSerial"`
	SystemPath    string `json:"systemPath,omitempty"`
	InstallerPath string `json:"installerPath,omitempty"`

	// Boot: which UEFI entry the target uses, and what the next boot relies on.
	UEFIEntry   string      `json:"uefiEntry,omitempty"`
	BootDepends BootDepends `json:"bootDepends,omitempty"`
	BootNext    string      `json:"bootNext,omitempty"`

	// Initrd prompt timing, so a slow unlock or a hidden prompt is
	// diagnosable.
	Prompt *PromptRecord `json:"prompt,omitempty"`

	Stages []StageRecord `json:"stages"`
	Notes  []string      `json:"notes,omitempty"`
}

// NewRun starts a record with a fresh id and this boot's id.
func NewRun(host, test string) *Run {
	return &Run{
		ID:      newRunID(),
		Host:    host,
		Test:    test,
		Status:  RunRunning,
		Started: now(),
		BootID:  bootID(),
	}
}

// Stage appends a stage outcome.
func (r *Run) Stage(s Stage, status, detail string) {
	r.Stages = append(r.Stages, StageRecord{Stage: s, Status: status, At: now(), Detail: detail})
}

// Fail ends the record as status with a reason.
func (r *Run) Fail(status RunStatus, reason string) {
	r.Status = status
	r.Finished = now()
	r.Notes = append(r.Notes, reason)
}

// Finish ends the record as done.
func (r *Run) Finish(note string) {
	r.Status = RunDone
	r.Finished = now()
	if note != "" {
		r.Notes = append(r.Notes, note)
	}
}

// RunPath is where a run's record lives: one file per run, under runs/.
func RunPath(stateDir, id string) string {
	return filepath.Join(stateDir, "runs", id+".json")
}

// Save writes the record atomically: a temp file, then a rename, so a crash
// never leaves half a record.
func (r *Run) Save(stateDir string) error {
	path := RunPath(stateDir, r.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := marshalRun(r)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// marshalRun is the record as the JSON on disk.
func marshalRun(r *Run) ([]byte, error) {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// LoadRun reads a record back.
func LoadRun(path string) (*Run, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r Run
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &r, nil
}

// now is the record's clock, RFC3339() with sub-second precision.
func now() string { return time.Now().Format(time.RFC3339Nano) }

// bootID is this boot's id: a run started before a reboot has another one.
func bootID() string {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// newRunID is a sortable id: UTC time, then random hex.
func newRunID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return time.Now().UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(b[:])
}
