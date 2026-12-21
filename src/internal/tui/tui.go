// Package tui is the terminal UI: the screens that collect the answers, then
// the engine, run on the same terminal so its output is seen live.
//
// The flow is splash, network, host, disk, the wipe confirmation, the LUKS
// passphrases, the account passwords, a review, the run, and the result. Esc
// goes back one screen wherever that makes sense (never out of the run), and
// Ctrl-C leaves from any screen before the run with exit status 0, leaving the
// root shell the installer started from.
//
// The engine runs on a goroutine of its own (see run.go), never on the UI's,
// with its output captured into the running screen. The steps it reports
// arrive over a channel as Progress values, which the running screen draws
// as a list with status glyphs.
package tui

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"time"

	"github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"

	"sunflake/installer/internal/answers"
	"sunflake/installer/internal/engine"
	"sunflake/installer/internal/hosts"
	"sunflake/installer/internal/lsblk"
)

// Options configure the UI. The function fields are the parts that touch
// the machine; a test replaces them.
type Options struct {
	Table  *hosts.Table
	Stdout io.Writer
	Stderr io.Writer

	// ListDisks lists whole disks and the installer's own disk.
	ListDisks func(ctx context.Context) ([]lsblk.Disk, string, error)
	// Probe checks the network.
	Probe func(ctx context.Context) engine.NetResult
	// Exec runs a command on the terminal and reports how it ended.
	Exec func(cmd *exec.Cmd, done tea.ExecCallback) tea.Cmd
	// RunEngine runs the install; nil means engine.Run. A test replaces it.
	RunEngine RunEngine
	// AnswersFile is where the answers are written for the engine.
	AnswersFile string
	// Progress carries the engine's step events while it runs. The TUI
	// creates it when nil, and its engine Progress hook sends into it from
	// the engine's goroutine (buffered, never a wait on the UI). A test may
	// supply its own channel to drive the running screen.
	Progress chan Progress
	// Splash is how long the splash screen waits before the network screen.
	// Zero uses the default; a negative value skips the wait (tests).
	Splash time.Duration
}

// defaultSplash is how long the wordmark stays before the network screen.
const defaultSplash = 1200 * time.Millisecond

// Run starts the UI and returns the process's exit status: the engine's
// after an install, 0 when the user left before running it.
func Run(ctx context.Context, opts Options) int {
	m := newModel(ctx, opts)
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithOutput(opts.Stdout))
	out, err := p.Run()
	if err != nil {
		fmt.Fprintln(opts.Stderr, "sunflake-install:", err)
		return 1
	}
	final := out.(model)
	// The result stays on the screen after the UI is gone.
	if final.final != "" {
		fmt.Fprintln(opts.Stdout, final.final)
	}
	return final.exitCode
}

// phase is the screen the UI is on. The order is the flow's order: back is
// the previous phase.
type phase int

const (
	phaseSplash phase = iota
	phaseNetwork
	phaseHost
	phaseDisk
	phaseDiskPath
	phaseConfirm
	phasePassphrases
	phasePasswords
	phaseReview
	phaseRunning
	phaseResult
)

// The network screen's actions, in order.
const (
	actionNmtui = iota
	actionRecheck
	actionContinue
)

type model struct {
	ctx      context.Context
	opts     Options
	paths    engine.Paths
	phase    phase
	width    int
	height   int
	net      engine.NetResult
	checking bool
	netPick  int

	disks   []lsblk.Disk
	diskErr string

	// v holds everything a huh field is bound to by pointer. It is heap
	// allocated: Update has a value receiver, so a pointer into the model
	// itself would be left writing to a stale copy of it.
	v             *values
	installerDisk string // base name of the disk the installer runs from
	note          string // shown on the result screen
	form          *huh.Form

	progress  stepList
	console   *console           // the engine's output, shown while it runs
	cancelRun context.CancelFunc // stops the engine, set while it runs
	runErr    error
	exitCode  int // the engine's exit status after a run
	pick      int // the result screen's choice
	final     string
}

type (
	netMsg   struct{ result engine.NetResult }
	disksMsg struct {
		disks     []lsblk.Disk
		installer string
		err       error
	}
	execMsg struct {
		kind string
		err  error
	}
	// progressMsg is one Progress from the engine's goroutine.
	progressMsg Progress
	// splashMsg ends the splash screen's wait.
	splashMsg struct{}
	quitMsg   struct{}
)

// values is what the huh fields are bound to. The model keeps a pointer to
// it (see model.v).
type values struct {
	ans         answers.Answers
	hostChoice  string // the host on the host screen
	diskChoice  string // OtherDisk means "Other (type a path)"
	diskPath    string // the typed path when OtherDisk was chosen
	passes      []string
	passConfirm []string
	rootConfirm string
	userConfirm string
}

func newModel(ctx context.Context, opts Options) model {
	paths := engine.DefaultPaths()
	if opts.AnswersFile == "" {
		opts.AnswersFile = paths.AnswersFile
	}
	if opts.ListDisks == nil {
		runner := engine.QuietRunner()
		opts.ListDisks = func(ctx context.Context) ([]lsblk.Disk, string, error) {
			return engine.ListDisks(ctx, runner, paths.InstallerLabel)
		}
	}
	if opts.Probe == nil {
		opts.Probe = func(ctx context.Context) engine.NetResult {
			return engine.ProbeNetwork(ctx, engine.CacheURL)
		}
	}
	if opts.Exec == nil {
		opts.Exec = tea.ExecProcess
	}
	m := model{ctx: ctx, opts: opts, paths: paths, checking: true, v: &values{}, console: newConsole()}
	if opts.Splash < 0 {
		m.phase = phaseNetwork
	}
	return m
}

func (m model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.probe(), m.loadDisks(), tea.WindowSize()}
	if m.phase == phaseSplash {
		delay := m.opts.Splash
		if delay == 0 {
			delay = defaultSplash
		}
		cmds = append(cmds, tea.Tick(delay, func(time.Time) tea.Msg { return splashMsg{} }))
	}
	return tea.Batch(cmds...)
}

func (m model) probe() tea.Cmd {
	return func() tea.Msg { return netMsg{m.opts.Probe(m.ctx)} }
}

func (m model) loadDisks() tea.Cmd {
	return func() tea.Msg {
		disks, installer, err := m.opts.ListDisks(m.ctx)
		return disksMsg{disks: disks, installer: installer, err: err}
	}
}

// listen is the command that waits for the next Progress on the channel, one
// at a time, so the running screen keeps receiving while it draws.
func (m model) listen() tea.Cmd {
	ch := m.opts.Progress
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		p, ok := <-ch
		if !ok {
			return nil
		}
		return progressMsg(p)
	}
}

// exec runs a command on the terminal through the UI's exec hook.
func (m model) exec(kind string, argv ...string) tea.Cmd {
	return m.opts.Exec(exec.Command(argv[0], argv[1:]...), func(err error) tea.Msg {
		return execMsg{kind: kind, err: err}
	})
}

// leaving is what stays on the screen after the UI is gone: the result
// when there is one, nothing otherwise.
func (m model) leaving() string {
	if m.phase == phaseResult {
		return m.resultText()
	}
	return ""
}

// quit leaves the UI with an exit status; final is printed after it is gone.
func (m *model) quit(code int, final string) tea.Cmd {
	m.exitCode = code
	m.final = final
	return func() tea.Msg { return quitMsg{} }
}

// back is Esc: the previous screen, or nothing where there is none. During
// the run and on the result screen Esc does nothing: the run is not
// interruptible from the UI, and the result asks for a choice.
func (m model) back() (tea.Model, tea.Cmd) {
	switch m.phase {
	case phaseSplash, phaseNetwork, phaseRunning, phaseResult:
		return m, nil
	case phaseHost:
		m.phase, m.form, m.netPick = phaseNetwork, nil, 0
	case phaseDisk:
		m.startHost()
	case phaseDiskPath:
		m.startHost()
	case phaseConfirm:
		m.startDisk()
	case phasePassphrases:
		m.startConfirm()
	case phasePasswords:
		if len(m.host().LuksDevices) == 0 {
			m.startConfirm()
		} else {
			m.startPassphrases()
		}
	case phaseReview:
		m.startPasswords()
	}
	return m, m.formCmd()
}

// formCmd is a new form's first command, or nil when there is no form.
func (m model) formCmd() tea.Cmd {
	if m.form == nil {
		return nil
	}
	return m.form.Init()
}

func key(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	case "end":
		return tea.KeyMsg{Type: tea.KeyEnd}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case quitMsg:
		return m, tea.Quit

	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m.forward(msg)

	case splashMsg:
		if m.phase == phaseSplash {
			m.phase = phaseNetwork
		}
		return m, nil

	case netMsg:
		m.net, m.checking = msg.result, false
		return m, nil

	case disksMsg:
		m.disks, m.diskErr, m.installerDisk = msg.disks, "", msg.installer
		if msg.err != nil {
			m.diskErr = msg.err.Error()
		}
		if m.phase == phaseHost && m.form == nil {
			m.startHost()
			return m, m.formCmd()
		}
		return m, nil

	case progressMsg:
		m.progress.apply(Progress(msg))
		return m, m.listen()

	case engineDoneMsg:
		return m.engineDone(msg)

	case tickMsg:
		if m.phase != phaseRunning {
			return m, nil
		}
		return m, tick()

	case execMsg:
		return m.execDone(msg)

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c":
			// While the engine runs, Ctrl-C cancels the engine (which
			// reports the interrupted step); from every other screen it
			// leaves.
			if m.phase == phaseRunning {
				if m.cancelRun != nil {
					m.cancelRun()
				}
				return m, nil
			}
			return m, m.quit(m.exitCode, m.leaving())
		case "q":
			// On screens that take no typed text, q leaves too. The VM smoke
			// test relies on this on the network screen.
			if m.phase == phaseSplash || m.phase == phaseNetwork || m.phase == phaseReview || m.phase == phaseResult {
				return m, m.quit(m.exitCode, m.leaving())
			}
		case "esc":
			if m.phase != phaseRunning && m.phase != phaseResult {
				return m.back()
			}
		}
	}

	switch m.phase {
	case phaseSplash:
		// Any key moves on.
		if _, ok := msg.(tea.KeyMsg); ok {
			m.phase = phaseNetwork
		}
		return m, nil
	case phaseNetwork:
		return m.updateNetwork(msg)
	case phaseReview:
		return m.updateReview(msg)
	case phaseResult:
		return m.updateResult(msg)
	case phaseRunning:
		return m.forward(msg)
	case phaseHost, phaseDisk, phaseDiskPath, phaseConfirm, phasePassphrases, phasePasswords:
		return m.updateForm(msg)
	}
	return m, nil
}

// forward passes a message to the current huh form, if there is one.
func (m model) forward(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.form != nil {
		next, cmd := m.form.Update(msg)
		m.form, _ = next.(*huh.Form)
		return m, cmd
	}
	return m, nil
}

func (m model) updateNetwork(msg tea.Msg) (tea.Model, tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	actions := m.networkActionIDs()
	switch keyMsg.String() {
	case "up", "k":
		m.netPick = (m.netPick - 1 + len(actions)) % len(actions)
	case "down", "j":
		m.netPick = (m.netPick + 1) % len(actions)
	case "enter":
		switch actions[m.netPick] {
		case actionNmtui:
			return m, m.exec("nmtui", "nmtui")
		case actionRecheck:
			m.checking = true
			return m, m.probe()
		case actionContinue:
			m.startHost()
			return m, m.formCmd()
		}
	}
	return m, nil
}

// networkActionIDs lists the actions; Continue is only offered once the
// network works.
func (m model) networkActionIDs() []int {
	actions := []int{actionNmtui, actionRecheck}
	if m.net.OK {
		actions = append(actions, actionContinue)
	}
	return actions
}

// networkActions lists the actions' labels, matching networkActionIDs.
func (m model) networkActions() []string {
	labels := map[int]string{actionNmtui: "Open nmtui", actionRecheck: "Re-check", actionContinue: "Continue"}
	var out []string
	for _, id := range m.networkActionIDs() {
		out = append(out, labels[id])
	}
	return out
}

// View draws the current screen.
func (m model) View() string {
	switch m.phase {
	case phaseSplash:
		return m.viewSplash()
	case phaseNetwork:
		return m.viewNetwork()
	case phaseRunning:
		return m.viewRunning()
	case phaseReview:
		return m.viewReview()
	case phaseResult:
		return m.viewResult()
	case phaseHost, phaseDisk, phaseDiskPath, phaseConfirm, phasePassphrases, phasePasswords:
		return m.viewForm()
	}
	return ""
}
