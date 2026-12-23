package tui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"sunflake/installer/internal/engine"
	"sunflake/installer/internal/hosts"
	"sunflake/installer/internal/lsblk"
)

const (
	luksSecret  = "luks-secret-value"
	rootSecret  = "root-secret-value"
	userSecret  = "user-secret-value"
	wipeConfirm = "WIPE /dev/nvme0n1"
)

// fakeExec records the commands the UI runs on the terminal, without running
// anything. With hold set a command never finishes, so a test can look at the
// UI meanwhile; otherwise it ends at once with err.
type fakeExec struct {
	calls [][]string
	err   error
	hold  bool
}

func (f *fakeExec) exec(cmd *exec.Cmd, done tea.ExecCallback) tea.Cmd {
	argv := append([]string(nil), cmd.Args...)
	f.calls = append(f.calls, argv)
	return func() tea.Msg {
		if f.hold {
			return nil
		}
		return done(f.err)
	}
}

// fakeEngine stands in for engine.Run: it records what the UI asked for,
// writes output to the console like the engine would, reports whatever
// progress the test queued, and ends with err. With hold set it waits for
// release instead of ending, so a test can look at the running screen.
type fakeEngine struct {
	calls   []engine.Options
	err     error
	hold    bool
	release chan error
	events  []Progress
	ch      chan<- Progress // where events go, when the test listens
	started chan struct{}   // closed when the test cancels the context
}

func (f *fakeEngine) run(ctx context.Context, opts engine.Options) error {
	f.calls = append(f.calls, opts)
	if opts.Stdout != nil {
		opts.Stdout.Write([]byte("$ disko --mode destroy,format,mount\n"))
	}
	for _, ev := range f.events {
		if ch := f.ch; ch != nil {
			ch <- ev
		}
	}
	if f.hold {
		select {
		case err := <-f.release:
			return err
		case <-ctx.Done():
			if f.started != nil {
				close(f.started)
			}
			return ctx.Err()
		}
	}
	return f.err
}

func newTestModel(t *testing.T) (model, *fakeExec) {
	m, fake, _ := newTestModelWith(t)
	return m, fake
}

// newTestModelWith is newTestModel, returning the fake engine too.
func newTestModelWith(t *testing.T) (model, *fakeExec, *fakeEngine) {
	t.Helper()
	table := &hosts.Table{PrivateInputs: []string{"buddybox"}, Hosts: map[string]*hosts.Host{
		"tower": {
			DiskoConfig:    "d.nix",
			HardwareConfig: "h.nix",
			LuksDevices:    []string{"cryptroot", "vault"},
			Passwords:      "firstboot",
			DesktopHome:    "user@tower-desktop",
		},
		"ancient": {
			DiskoConfig:    "d.nix",
			HardwareConfig: "h.nix",
			LuksDevices:    []string{"cryptroot"},
			Passwords:      "sops",
			DesktopHome:    "user@ancient-desktop",
		},
	}}
	fake := &fakeExec{hold: true}
	eng := &fakeEngine{hold: true, release: make(chan error, 1), started: make(chan struct{})}
	dir := t.TempDir()
	m := newModel(context.Background(), Options{
		Table:       table,
		AnswersFile: filepath.Join(dir, "answers.json"),
		Splash:      -1, // no splash wait
		RunEngine:   eng.run,
		ListDisks: func(context.Context) ([]lsblk.Disk, string, error) {
			return []lsblk.Disk{
				{Name: "nvme0n1", Size: 500107862016, Model: "Samsung SSD 970", Type: "disk", Tran: "nvme"},
				{Name: "sda", Type: "disk", Tran: "usb"},
				{Name: "sr0", Type: "rom"},
			}, "sr0", nil
		},
		Probe: func(context.Context) engine.NetResult { return engine.NetResult{OK: true, Detail: "HTTP 200"} },
		Exec:  fake.exec,
	})
	// The live ISO writes state to /run, but the package's tests run in a Nix
	// build sandbox where /run is not writable. Point the UI's temporary state
	// at this test's temp directory, just as the engine tests do.
	m.paths.StateDir = filepath.Join(dir, "run", "sunflake")
	m.paths.LogFile = filepath.Join(m.paths.StateDir, "install.log")
	return m, fake, eng
}

// drive feeds messages to the model like Bubble Tea would: it runs the
// command each update returns and feeds the resulting message back. A
// command that does not answer at once is dropped: the cursor's blink and
// the spinner's tick wait on purpose, and nothing in the UI listens to
// them. It stops at quitMsg.
func drive(m model, msgs ...tea.Msg) model {
	queue := append([]tea.Msg(nil), msgs...)
	for steps := 0; len(queue) > 0; steps++ {
		if steps > 10000 {
			panic("drive: the model did not settle")
		}
		msg := queue[0]
		queue = queue[1:]
		next, cmd := m.Update(msg)
		m = next.(model)
		if _, done := msg.(quitMsg); done {
			return m
		}
		if cmd != nil {
			queue = append(queue, runAll(cmd)...)
		}
	}
	return m
}

// runAll runs a command the way Bubble Tea's program does: a batch or a
// sequence is expanded and each part runs on its own, so a part that waits
// forever (the cursor's blink, the spinner's tick) holds up nothing.
func runAll(cmd tea.Cmd) []tea.Msg {
	msg := runForAWhile(cmd)
	switch msg := msg.(type) {
	case nil:
		return nil
	case tea.BatchMsg:
		var msgs []tea.Msg
		for _, c := range msg {
			msgs = append(msgs, runAll(c)...)
		}
		return msgs
	}
	if cmds, ok := sequenceCommands(msg); ok {
		var msgs []tea.Msg
		for _, c := range cmds {
			msgs = append(msgs, runAll(c)...)
		}
		return msgs
	}
	return []tea.Msg{msg}
}

// sequenceCommands unwraps tea.sequenceMsg, which is unexported: a sequence
// is a slice of commands the program runs one after the other.
func sequenceCommands(msg tea.Msg) ([]tea.Cmd, bool) {
	v := reflect.ValueOf(msg)
	if v.Kind() != reflect.Struct || v.Type().Name() != "sequenceMsg" || v.NumField() != 1 || v.Field(0).Kind() != reflect.Slice {
		return nil, false
	}
	field := v.Field(0)
	cmds := make([]tea.Cmd, field.Len())
	for i := range cmds {
		cmds[i], _ = field.Index(i).Interface().(tea.Cmd)
	}
	return cmds, true
}

// runForAWhile runs a command and gives it a moment to answer.
func runForAWhile(cmd tea.Cmd) tea.Msg {
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		return msg
	case <-time.After(2 * time.Millisecond):
		return nil
	}
}

// ready is a model on the network screen with its answer and its disks in.
func ready(t *testing.T) (model, *fakeExec) {
	m, fake, _ := readyWith(t)
	return m, fake
}

// readyWith is ready, returning the fake engine too.
func readyWith(t *testing.T) (model, *fakeExec, *fakeEngine) {
	t.Helper()
	m, fake, eng := newTestModelWith(t)
	m = drive(m, tea.WindowSizeMsg{Width: 80, Height: 24}, m.probe()(), m.loadDisks()())
	return m, fake, eng
}

// typed turns a string into the key messages that enter it.
func typed(s string) []tea.Msg {
	var msgs []tea.Msg
	for _, r := range s {
		switch r {
		case '\b':
			msgs = append(msgs, tea.KeyMsg{Type: tea.KeyBackspace})
		default:
			msgs = append(msgs, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
	}
	return msgs
}

func keys(s ...string) []tea.Msg {
	var msgs []tea.Msg
	for _, k := range s {
		msgs = append(msgs, key(k))
	}
	return msgs
}

func erase(n int) []tea.Msg { return typed(strings.Repeat("\b", n)) }

// quitBy presses k, which must end the UI, and returns the final model.
func (m model) quitBy(t *testing.T, k string) model {
	t.Helper()
	next, cmd := m.Update(key(k))
	m = next.(model)
	if cmd == nil {
		t.Fatalf("%s did not end the UI (phase %d)", k, m.phase)
	}
	msg := cmd()
	if _, ok := msg.(quitMsg); !ok {
		t.Fatalf("%s produced %T, want quitMsg", k, msg)
	}
	next, cmd = m.Update(msg)
	m = next.(model)
	if cmd == nil {
		t.Fatal("quitMsg did not make the program quit")
	}
	return m
}

// answerSecretTypes enters a secret twice, with a wrong repeat in between
// that must be refused, on whichever form is current.
func answerSecretTypes(t *testing.T, m model, secret string, p phase) model {
	t.Helper()
	m = drive(m, typed(secret)...)
	m = drive(m, key("enter"))
	m = drive(m, typed("mismatch")...)
	m = drive(m, key("enter"))
	if m.phase != p {
		t.Fatalf("a repeat that differs was accepted on phase %d", p)
	}
	m = drive(m, erase(len("mismatch"))...)
	m = drive(m, typed(secret)...)
	return drive(m, key("enter"))
}

// answerPassphrases answers every LUKS device on the passphrase screen.
func answerPassphrases(t *testing.T, m model) model {
	t.Helper()
	for _, secret := range []string{luksSecret, luksSecret + "2"} {
		m = answerSecretTypes(t, m, secret, phasePassphrases)
	}
	if m.phase != phasePasswords {
		t.Fatalf("passphrases: phase %d", m.phase)
	}
	return m
}

// answerPasswords answers root and user on the password screen.
func answerPasswords(t *testing.T, m model) model {
	t.Helper()
	for _, secret := range []string{rootSecret, userSecret} {
		m = answerSecretTypes(t, m, secret, phasePasswords)
	}
	if m.phase != phaseReview {
		t.Fatalf("passwords: phase %d", m.phase)
	}
	return m
}

// answerConfirm types the confirmation, first wrongly, on the confirmation
// screen.
func answerConfirm(t *testing.T, m model) model {
	t.Helper()
	m = drive(m, erase(len(m.v.ans.Confirm))...)
	m = drive(m, typed("wipe /dev/nvme0n1")...)
	m = drive(m, key("enter"))
	if m.phase != phaseConfirm {
		t.Fatal("a confirmation that differs was accepted")
	}
	m = drive(m, erase(len("wipe /dev/nvme0n1"))...)
	m = drive(m, typed(wipeConfirm)...)
	m = drive(m, key("enter"))
	if m.phase != phasePassphrases {
		t.Fatalf("confirmation: phase %d", m.phase)
	}
	return m
}

// toReview answers every screen up to the review, from wherever the model
// is: the network screen, the host screen, the disk screen, or later.
func toReview(t *testing.T, m model) model {
	t.Helper()
	switch m.phase {
	case phaseNetwork:
		m = drive(m, keys("down", "down", "enter")...) // Continue
		fallthrough
	case phaseHost:
		if m.phase != phaseHost {
			t.Fatalf("Continue: phase %d", m.phase)
		}
		m = drive(m, key("enter")) // host
		fallthrough
	case phaseDisk:
		if m.phase != phaseDisk {
			t.Fatalf("host: phase %d", m.phase)
		}
		m = drive(m, key("enter")) // disk
		if m.phase != phaseConfirm {
			t.Fatalf("disk: phase %d", m.phase)
		}
		fallthrough
	case phaseConfirm:
		m = answerConfirm(t, m)
		fallthrough
	case phasePassphrases:
		m = answerPassphrases(t, m)
		m = answerPasswords(t, m)
	}
	if m.phase != phaseReview {
		t.Fatalf("toReview ended on phase %d", m.phase)
	}
	return m
}

func TestSplash(t *testing.T) {
	m, _ := newTestModel(t)
	m.phase = phaseSplash
	m = drive(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	if m.phase != phaseSplash {
		t.Fatalf("the UI does not open on the splash screen: phase %d", m.phase)
	}
	view := m.View()
	for _, want := range []string{"| __|", "grown from one seed", "Press any key"} {
		if !strings.Contains(view, want) {
			t.Errorf("the splash screen is missing %q:\n%s", want, view)
		}
	}
	// Any key moves on, and the splash's timer is harmless afterwards.
	m = drive(m, key("x"), splashMsg{})
	if m.phase != phaseNetwork {
		t.Fatalf("a key on the splash did not reach the network screen: phase %d", m.phase)
	}
	// q leaves from the splash too.
	m2, _ := newTestModel(t)
	m2.phase = phaseSplash
	m2 = drive(m2, tea.WindowSizeMsg{Width: 80, Height: 24})
	if out := m2.quitBy(t, "q"); out.exitCode != 0 {
		t.Errorf("q on the splash: exit %d", out.exitCode)
	}
}

func TestNetworkScreen(t *testing.T) {
	m, fake := newTestModel(t)
	m = drive(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	view := m.View()
	for _, want := range []string{"checking that cache.nixos.org", "Open nmtui", "Re-check", "Ctrl-Alt-F2"} {
		if !strings.Contains(view, want) {
			t.Errorf("the network screen is missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Continue") {
		t.Error("Continue is offered before the probe answered")
	}

	// A failed probe: no Continue, and the way out is on the screen.
	m = drive(m, netMsg{engine.NetResult{Detail: "no route to host"}})
	if view = m.View(); !strings.Contains(view, "no route to host") || !strings.Contains(plain(view), plain(engine.NetworkHelp)) {
		t.Errorf("a failed probe does not explain itself:\n%s", view)
	}
	if strings.Contains(view, "> Continue") {
		t.Error("Continue is offered when the network is down")
	}
	// Re-check probes again (the fake answers well this time).
	m = drive(m, key("down"), key("enter")) // Re-check
	if m.phase != phaseNetwork || !m.net.OK || len(fake.calls) != 0 {
		t.Fatalf("Re-check: phase %d, network ok %t, calls %v", m.phase, m.net.OK, fake.calls)
	}
	fake.hold = false
	m = drive(m, key("up"), key("enter")) // Open nmtui
	if len(fake.calls) != 1 || strings.Join(fake.calls[0], " ") != "nmtui" {
		t.Fatalf("Open nmtui ran %v", fake.calls)
	}

	// A good probe offers Continue.
	m = drive(m, netMsg{engine.NetResult{OK: true, Detail: "HTTP 200"}})
	if view = m.View(); !strings.Contains(view, "Continue") || !strings.Contains(view, "network has to work first") {
		t.Errorf("Continue is not offered when the network works:\n%s", view)
	}

	// q and Ctrl-C leave with exit status 0 from the network screen. The VM
	// smoke test relies on this.
	if out := m.quitBy(t, "q"); out.exitCode != 0 || out.final != "" {
		t.Errorf("q: exit %d, final %q", out.exitCode, out.final)
	}
	if out := m.quitBy(t, "ctrl+c"); out.exitCode != 0 {
		t.Errorf("Ctrl-C: exit %d", out.exitCode)
	}
}

func TestCtrlCLeavesEveryScreenBeforeTheRun(t *testing.T) {
	m, _ := ready(t)
	for _, p := range []phase{phaseNetwork, phaseHost, phaseDisk, phaseConfirm, phasePassphrases, phasePasswords} {
		if m.phase != p {
			t.Fatalf("on phase %d, expected %d", m.phase, p)
		}
		if out := m.quitBy(t, "ctrl+c"); out.exitCode != 0 {
			t.Errorf("Ctrl-C on phase %d: exit %d", p, out.exitCode)
		}
		switch p {
		case phaseNetwork:
			m = drive(m, keys("down", "down", "enter")...)
		case phaseHost:
			m = drive(m, key("enter"))
		case phaseDisk:
			m = drive(m, key("enter"))
		case phaseConfirm:
			m = answerConfirm(t, m)
		case phasePassphrases:
			m = answerPassphrases(t, m)
		}
	}
}

func TestUnencryptedHostSkipsPassphrases(t *testing.T) {
	m, _, _ := readyWith(t)
	m.opts.Table = &hosts.Table{PrivateInputs: []string{"buddybox"}, Hosts: map[string]*hosts.Host{
		"plain": {
			DiskoConfig:    "d.nix",
			HardwareConfig: "h.nix",
			Passwords:      "firstboot",
			DesktopHome:    "user@plain-desktop",
		},
	}}
	m = drive(m, keys("down", "down", "enter")...) // Continue -> host screen
	if m.phase != phaseHost {
		t.Fatalf("Continue: phase %d", m.phase)
	}
	if !strings.Contains(plain(m.View()), "plain") {
		t.Errorf("host screen is missing plain:\n%s", m.View())
	}
	m = drive(m, key("enter")) // host -> disk
	m = drive(m, key("enter")) // disk -> confirmation
	if m.phase != phaseConfirm {
		t.Fatalf("disk: phase %d", m.phase)
	}
	m = drive(m, erase(len(m.v.ans.Confirm))...)
	m = drive(m, typed(wipeConfirm)...)
	m = drive(m, key("enter"))
	if m.phase != phasePasswords {
		t.Fatalf("confirm: phase %d, want passwords (no LUKS screen)", m.phase)
	}
	// Esc returns to the confirmation screen, since there is no passphrase
	// screen between it and the passwords.
	m = drive(m, key("esc"))
	if m.phase != phaseConfirm {
		t.Fatalf("back from passwords: phase %d, want confirmation", m.phase)
	}
	m = drive(m, typed(wipeConfirm)...)
	m = drive(m, key("enter"))
	m = answerPasswords(t, m)
	view := plain(m.View())
	for _, want := range []string{"plain", "unencrypted install", "none"} {
		if !strings.Contains(view, want) {
			t.Errorf("review is missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "a passphrase is set for each") {
		t.Errorf("unencrypted review mentions passphrases:\n%s", view)
	}
	// Starting the run writes an answers file without any LUKS entries.
	m = drive(m, key("enter"))
	if m.phase != phaseRunning {
		t.Fatalf("review Enter: phase %d, runErr=%v", m.phase, m.runErr)
	}
	data, err := os.ReadFile(m.opts.AnswersFile)
	if err != nil {
		t.Fatalf("answers file: %v", err)
	}
	if !strings.Contains(string(data), `"host":"plain"`) || strings.Contains(string(data), "cryptroot") {
		t.Errorf("answers file = %s", data)
	}
	m = drive(m, engineDoneMsg{})
	if m.phase != phaseResult {
		t.Fatalf("engineDone: phase %d", m.phase)
	}
	if view := m.View(); strings.Contains(view, "LUKS passphrases") || !strings.Contains(view, "prebuilt desktop") || !strings.Contains(view, "optional app and agent suite") || !strings.Contains(view, "rebuild home") {
		t.Errorf("result screen for an unencrypted host:\n%s", view)
	}
}

func TestHostScreen(t *testing.T) {
	m, _ := ready(t)
	m = drive(m, keys("down", "down", "enter")...)
	m = drive(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	if m.phase != phaseHost {
		t.Fatalf("Continue did not open the host screen: phase %d", m.phase)
	}
	view := m.View()
	for _, want := range []string{"Host", "tower", "2 LUKS devices"} {
		if !strings.Contains(view, want) {
			t.Errorf("the host screen is missing %q:\n%s", want, view)
		}
	}
	// A host the installer cannot install is not offered, and is explained.
	if strings.Contains(view, "> ancient") {
		t.Errorf("the uninstallable host is selectable:\n%s", view)
	}
	if !strings.Contains(view, "ancient") || !strings.Contains(view, "passwords = \"sops\"") {
		t.Errorf("the uninstallable host is not explained:\n%s", view)
	}
	// The first option is chosen already: Enter goes on to the disk.
	m = drive(m, key("enter"))
	if m.phase != phaseDisk || m.v.ans.Host != "tower" {
		t.Fatalf("Enter on the host screen: phase %d, host %q", m.phase, m.v.ans.Host)
	}
}

func TestDiskScreenShowsEveryDisk(t *testing.T) {
	m, _ := ready(t)
	m = drive(m, keys("down", "down", "enter")...) // Continue
	m = drive(m, key("enter"))                     // host
	view := m.View()
	for _, want := range []string{"/dev/nvme0n1", "465.8 GiB", "Samsung SSD 970", "nvme", "Other (type a path)"} {
		if !strings.Contains(view, want) {
			t.Errorf("the disk screen is missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "/dev/sda") {
		t.Error("the disk screen offers /dev/sda (a usb disk)")
	}
	// /dev/sr0 is the installer's own disk: named as not offered, never as
	// an option.
	if strings.Contains(view, "> /dev/sr0") || strings.Contains(view, "  /dev/sr0  ") {
		t.Errorf("the disk screen offers /dev/sr0:\n%s", view)
	}
	// The installer's own disk is named as not offered.
	if !strings.Contains(view, "installer runs from /dev/sr0") {
		t.Errorf("the disk screen does not mark the installer's disk:\n%s", view)
	}
}

func TestDiskScreenWithAnInstallerDiskOnAMachine(t *testing.T) {
	m, _ := newTestModel(t)
	m.opts.ListDisks = func(context.Context) ([]lsblk.Disk, string, error) {
		return []lsblk.Disk{
			{Name: "sda", Size: 512 << 30, Type: "disk", Tran: "sata", Model: "target"},
			{Name: "sdb", Size: 16 << 30, Type: "disk", Tran: "usb", Model: "the stick"},
		}, "sdb", nil
	}
	m = drive(m, tea.WindowSizeMsg{Width: 80, Height: 24}, m.probe()(), m.loadDisks()())
	m = drive(m, keys("down", "down", "enter")...) // Continue
	m = drive(m, key("enter"))                     // host
	view := m.View()
	if !strings.Contains(view, "/dev/sda") {
		t.Errorf("the target disk is not offered:\n%s", view)
	}
	if strings.Contains(view, "/dev/sdb  ") {
		t.Errorf("the installer's own disk is selectable:\n%s", view)
	}
	if !strings.Contains(view, "installer runs from /dev/sdb") {
		t.Errorf("the installer's disk is not marked:\n%s", view)
	}
}

func TestTypedDiskPath(t *testing.T) {
	m, _ := ready(t)
	m = drive(m, keys("down", "down", "enter")...) // Continue
	m = drive(m, key("enter"))                     // host
	// Choose "Other (type a path)": down from the first (only real) disk.
	m = drive(m, key("down"))
	m = drive(m, key("enter"))
	if m.phase != phaseDiskPath {
		t.Fatalf("Other did not ask for a path (phase %d)", m.phase)
	}
	m = drive(m, typed("relative/path")...)
	m = drive(m, key("enter"))
	if m.phase != phaseDiskPath {
		t.Fatal("a path outside /dev was accepted")
	}
	m = drive(m, erase(len("relative/path"))...)
	m = drive(m, typed("/dev/disk/by-id/nvme-XYZ")...)
	m = drive(m, key("enter"))
	if m.phase != phaseConfirm || m.v.ans.Disk != "/dev/disk/by-id/nvme-XYZ" {
		t.Fatalf("typed path: phase %d, disk %q", m.phase, m.v.ans.Disk)
	}
	if !strings.Contains(m.View(), wipeConfirmFor("/dev/disk/by-id/nvme-XYZ")) {
		t.Errorf("the confirmation does not name the typed disk:\n%s", m.View())
	}
}

func wipeConfirmFor(disk string) string { return "WIPE " + disk }

// plain strips the box border and collapses whitespace, so a test can match
// a sentence the box wrapped across lines.
func plain(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune("\u250c\u2510\u2514\u2518\u2500\u2502", r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func TestReviewRunAndResult(t *testing.T) {
	m, fake, _ := readyWith(t)
	m = toReview(t, m)

	view := m.View()
	for _, want := range []string{"tower", "/dev/nvme0n1", wipeConfirm, "cryptroot, vault"} {
		if !strings.Contains(view, want) {
			t.Errorf("the review is missing %q:\n%s", want, view)
		}
	}
	for _, secret := range []string{luksSecret, rootSecret, userSecret} {
		if strings.Contains(view, secret) {
			t.Errorf("the review shows the secret %q", secret)
		}
	}

	// Esc returns to the passwords screen with the answers kept.
	m = drive(m, key("esc"))
	if m.phase != phasePasswords || m.v.ans.Host != "tower" || m.v.ans.Disk != "/dev/nvme0n1" {
		t.Fatalf("back: phase %d, disk %q, host %q", m.phase, m.v.ans.Disk, m.v.ans.Host)
	}
	// The passwords are asked again from scratch: a secret is never
	// prefilled.
	if m.v.ans.RootPassword != "" {
		t.Error("the root password survived going back")
	}
	m = answerPasswords(t, m)

	// Enter on the review starts the engine with the answers file.
	m = drive(m, key("enter"))
	if m.phase != phaseRunning {
		t.Fatalf("Enter on the review: phase %d, runErr=%v", m.phase, m.runErr)
	}
	data, err := os.ReadFile(m.opts.AnswersFile)
	if err != nil {
		t.Fatalf("the answers file was not written: %v", err)
	}
	info, _ := os.Stat(m.opts.AnswersFile)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("answers file mode = %o, want 600", info.Mode().Perm())
	}
	for _, want := range []string{`"host":"tower"`, `"disk":"/dev/nvme0n1"`, `"confirm":"` + wipeConfirm + `"`,
		`"cryptroot":"` + luksSecret + `"`, `"vault":"` + luksSecret + `2"`,
		`"rootPassword":"` + rootSecret + `"`, `"userPassword":"` + userSecret + `"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the answers file is missing %s: %s", want, data)
		}
	}
	// Ctrl-C while the engine runs is the engine's, not the UI's.
	next, _ := m.Update(key("ctrl+c"))
	if after := next.(model); after.exitCode != 0 || after.phase != phaseRunning {
		t.Error("Ctrl-C during the run ended the UI")
	}

	// A successful engine: exit 0, the receipt, and the answers file gone.
	m = drive(m, engineDoneMsg{})
	if m.phase != phaseResult || m.exitCode != 0 {
		t.Fatalf("after a successful run: phase %d, exit %d", m.phase, m.exitCode)
	}
	if _, err := os.Stat(m.opts.AnswersFile); !os.IsNotExist(err) {
		t.Error("the answers file survived the run")
	}
	view = m.View()
	// The box wraps long lines, so assert fragments that survive the wrap.
	for _, want := range []string{"The install finished", "Reboot", "Return to shell", "LUKS passphrase of `cryptroot`", "is not unlocked at boot", "prebuilt desktop", "optional app and agent suite", "rebuild home"} {
		if !strings.Contains(view, want) {
			t.Errorf("the result screen is missing %q:\n%s", want, view)
		}
	}

	// "Return to shell" leaves the receipt on the screen and exits 0.
	out := drive(m, key("down")).quitBy(t, "enter")
	if out.exitCode != 0 || !strings.Contains(out.final, "rebuild home") {
		t.Errorf("return to shell: exit %d, final %q", out.exitCode, out.final)
	}

	// "Reboot" runs reboot on the terminal.
	fake.calls = nil
	m = drive(m, key("enter")) // Reboot is the first choice
	if m.phase != phaseRunning || len(fake.calls) != 1 || strings.Join(fake.calls[0], " ") != "reboot" {
		t.Fatalf("Reboot: phase %d, calls %v", m.phase, fake.calls)
	}
	// reboot only returns when it failed; then the screen says so.
	m = drive(m, execMsg{kind: "reboot", err: errors.New("reboot: failed")})
	if m.phase != phaseResult || !strings.Contains(m.View(), "did not reboot") || strings.Contains(m.View(), "did not finish") {
		t.Fatalf("a failed reboot is reported as a failed install:\n%s", m.View())
	}
}

func TestFailedRun(t *testing.T) {
	m, _, _ := readyWith(t)
	// A real exit status, from a process that really failed: the engine's
	// StepError maps to exit 1, a refusal to exit 2.
	refused := &engine.RefusedError{Reasons: []string{"disk /dev/nvme0n1 has mounted partitions"}}
	m = drive(drive(toReview(t, m), key("enter")), engineDoneMsg{err: refused})
	if m.phase != phaseResult || m.exitCode != 2 {
		t.Fatalf("after a refused run: phase %d, exit %d", m.phase, m.exitCode)
	}
	view := m.View()
	for _, want := range []string{"did not finish", "pre-flight refused", engine.DefaultPaths().LogFile, "Return to shell"} {
		if !strings.Contains(view, want) {
			t.Errorf("the failure screen is missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Reboot") {
		t.Error("a failed install offers Reboot")
	}
	if _, err := os.Stat(m.opts.AnswersFile); !os.IsNotExist(err) {
		t.Error("the answers file survived a failed run")
	}
	out := m.quitBy(t, "q")
	if out.exitCode != 2 || !strings.Contains(out.final, "did not finish") {
		t.Errorf("leaving after failure: exit %d, final %q", out.exitCode, out.final)
	}
}

func TestNetworkScreenWithoutDisksStillOffersOther(t *testing.T) {
	m, _ := newTestModel(t)
	m.opts.ListDisks = func(context.Context) ([]lsblk.Disk, string, error) {
		return nil, "", context.DeadlineExceeded
	}
	m = drive(drive(m, m.probe()()), keys("down", "down", "enter")...)
	m = drive(m, m.loadDisks()())
	m = drive(m, key("enter")) // host -> disk
	view := m.View()
	if !strings.Contains(view, "could not list disks") || !strings.Contains(view, "Other (type a path)") {
		t.Fatalf("a failed listing broke the disk screen:\n%s", view)
	}
}

func TestEscGoesBack(t *testing.T) {
	m, _ := ready(t)
	m = drive(m, keys("down", "down", "enter")...) // Continue
	// Host -> network.
	m = drive(m, key("esc"))
	if m.phase != phaseNetwork {
		t.Fatalf("Esc on the host screen: phase %d", m.phase)
	}
	// Network has nothing before it.
	m = drive(m, key("esc"))
	if m.phase != phaseNetwork {
		t.Fatalf("Esc on the network screen: phase %d", m.phase)
	}
	// Host -> disk -> host again, with the host kept.
	m = drive(m, keys("down", "down", "enter")...)
	m = drive(m, key("enter")) // host
	m = drive(m, key("enter")) // disk
	if m.phase != phaseConfirm {
		t.Fatalf("disk: phase %d", m.phase)
	}
	m = drive(m, key("esc")) // back to the disk screen
	if m.phase != phaseDisk || m.v.ans.Host != "tower" {
		t.Fatalf("Esc on the confirmation: phase %d, host %q", m.phase, m.v.ans.Host)
	}
	m = drive(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = drive(m, key("esc")) // back to the host screen
	if m.phase != phaseHost || m.v.hostChoice != "tower" {
		t.Fatalf("Esc on the disk screen: phase %d, host %q", m.phase, m.v.hostChoice)
	}
	// And forward again reaches the confirmation with the same disk. One
	// drive per form: a form takes keys only once its Init has run.
	m = drive(m, key("enter")) // host
	m = drive(m, key("enter")) // disk
	if m.phase != phaseConfirm || m.v.ans.Disk != "/dev/nvme0n1" {
		t.Fatalf("forward again: phase %d, disk %q", m.phase, m.v.ans.Disk)
	}
	// Esc from the passwords screen re-asks the passphrases.
	m = answerConfirm(t, m)
	m = answerPassphrases(t, m)
	m = drive(m, key("esc"))
	if m.phase != phasePassphrases {
		t.Fatalf("Esc on the passwords screen: phase %d", m.phase)
	}
}
