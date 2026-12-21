package tui

import (
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/bubbletea"

	"sunflake/installer/internal/answers"
	"sunflake/installer/internal/engine"
	"sunflake/installer/internal/lsblk"
	"sunflake/installer/internal/theme"
)

// viewSplash is the first screen: the wordmark, the tagline and one hint.
func (m model) viewSplash() string {
	body := strings.Join([]string{
		theme.Title.Render(theme.Tagline),
		"",
		theme.MutedStyle.Render("Installing a whole machine: network, host, disk, secrets."),
	}, "\n")
	return strings.Join([]string{
		theme.BannerView(),
		theme.Boxed("", body, m.boxWidth()),
		"",
		theme.Hint.Render("Press any key to begin · Ctrl-C leaves"),
	}, "\n\n")
}

// boxWidth is the width to draw boxes at: the terminal's, capped, or none
// before the terminal reported its size.
func (m model) boxWidth() int {
	if m.width <= 0 {
		return 0
	}
	return min(m.width, 100)
}

// viewNetwork is the network screen: the probe's result, how to fix it, and
// the actions.
func (m model) viewNetwork() string {
	var b strings.Builder
	switch {
	case m.checking:
		b.WriteString(theme.MutedStyle.Render("... checking that cache.nixos.org answers"))
	case m.net.OK:
		b.WriteString(theme.SuccessStyle.Render("[ok] " + m.net.String()))
	default:
		b.WriteString(theme.ErrorStyle.Render("[!!] " + m.net.String()))
	}
	b.WriteString("\n\n")
	b.WriteString(theme.Text.Render("The install downloads the system from cache.nixos.org, so the\nnetwork has to work first."))
	b.WriteString("\n")
	b.WriteString(theme.MutedStyle.Render(engine.NetworkHelp))
	b.WriteString("\n\n")
	for i, label := range m.networkActions() {
		// Not the dim style: the actions are the screen's only input, and
		// dim green is unreadable on a washed-out laptop panel (and to the
		// VM test's OCR).
		marker, style := "  ", theme.Text
		if i == m.netPick {
			marker, style = "> ", theme.Selected
		}
		b.WriteString(style.Render(marker + label))
		b.WriteString("\n")
	}
	return theme.Screen("Network", b.String(), "up/down choose · Enter runs · q or Ctrl-C leaves (a root shell stays here)", m.width)
}

// viewReview shows every answer except the secrets.
func (m model) viewReview() string {
	host := m.host()
	luks := "none (unencrypted install)"
	if len(host.LuksDevices) > 0 {
		luks = strings.Join(host.LuksDevices, ", ") + " (a passphrase is set for each)"
	}
	rows := [][2]string{
		{"Host", m.v.ans.Host},
		{"Disk", m.v.ans.Disk + m.diskNote()},
		{"You typed", m.v.ans.Confirm},
		{"LUKS devices", luks},
		{"Passwords", "root and user are set"},
	}
	var b strings.Builder
	for _, row := range rows {
		b.WriteString(theme.MutedStyle.Render(fmt.Sprintf("%-14s", row[0])))
		b.WriteString(theme.Text.Render(row[1]))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(theme.WarnStyle.Render("Everything on " + m.v.ans.Disk + " is erased. This cannot be undone."))
	return theme.Screen("Review", b.String(),
		"Enter starts the install · Esc goes back · q or Ctrl-C leaves", m.width)
}

// diskNote describes the chosen disk when it is one lsblk listed.
func (m model) diskNote() string {
	for _, d := range m.disks {
		if "/dev/"+d.Name == m.v.ans.Disk {
			return fmt.Sprintf("  (%s, %s)", lsblk.GiB(d.Size), strings.TrimSpace(d.Model+" "+d.Serial))
		}
	}
	return ""
}

// consoleLines is how many of the engine's lines the running screen shows:
// what is left of the terminal's height after the steps, with a minimum so a
// short terminal still shows some.
func (m model) consoleLines() int {
	if m.height <= 0 {
		return 12
	}
	return max(6, m.height-len(m.progress.steps)-12)
}

// glyph is a step's status mark.
func glyph(state stepState) (string, func(...string) string) {
	switch state {
	case stepRunning:
		return ">>", theme.Selected.Render
	case stepDone:
		return "[ok]", theme.SuccessStyle.Render
	case stepFailed:
		return "[!!]", theme.ErrorStyle.Render
	}
	return "[ ]", theme.DimStyle.Render
}

// viewRunning is the install in progress: the step list with status glyphs,
// and a note that the engine's own output is on the terminal below it.
func (m model) viewRunning() string {
	var b strings.Builder
	if len(m.progress.steps) == 0 {
		b.WriteString(theme.MutedStyle.Render("Starting the engine…"))
		b.WriteString("\n")
	} else {
		total := m.progress.total
		if total < len(m.progress.steps) {
			total = len(m.progress.steps)
		}
		for i, st := range m.progress.steps {
			mark, style := glyph(st.state)
			title := st.title
			if title == "" {
				title = "step " + fmt.Sprint(i+1)
			}
			b.WriteString(style(fmt.Sprintf("%s [%d/%d] %s", mark, i+1, total, title)))
			b.WriteString("\n")
		}
	}
	if finished, failed := m.progress.done(); finished && !failed {
		b.WriteString("\n" + theme.SuccessStyle.Render("Every step finished.") + "\n")
	}
	// The engine's own output, the last lines of it. The box wraps it, so a
	// long line is not cut off.
	if lines := m.console.tail(m.consoleLines()); len(lines) > 0 {
		b.WriteString("\n" + theme.DimStyle.Render(strings.Repeat("-", min(40, m.boxWidth()-6))) + "\n")
		b.WriteString(theme.MutedStyle.Render(strings.Join(lines, "\n")))
	}
	b.WriteString("\n\n" + theme.Hint.Render("The full log is "+m.paths.LogFile+" · Ctrl-C stops the install"))
	return theme.Screen("Installing", b.String(), "", m.width)
}

// viewResult is the last screen: what happened, and what to do next.
func (m model) viewResult() string {
	var b strings.Builder
	if m.runErr != nil {
		b.WriteString(theme.ErrorStyle.Render("The install did not finish."))
		b.WriteString("\n\n")
		b.WriteString(theme.Text.Render(fmt.Sprint(m.runErr)))
		b.WriteString("\n\n")
		b.WriteString(theme.MutedStyle.Render("The full log is " + m.paths.LogFile + "."))
		b.WriteString("\n")
	} else {
		b.WriteString(theme.SuccessStyle.Render("The install finished."))
		b.WriteString("\n\n")
		b.WriteString(theme.Text.Render(engine.Receipt(m.v.ans.Host, m.host())))
		b.WriteString("\n")
	}
	if m.note != "" {
		b.WriteString("\n" + theme.WarnStyle.Render(m.note) + "\n")
	}
	b.WriteString("\n")
	for i, label := range m.resultActions() {
		marker, style := "  ", theme.DimStyle
		if i == m.pick {
			marker, style = "> ", theme.Selected
		}
		b.WriteString(style.Render(marker + label))
		b.WriteString("\n")
	}
	return theme.Screen("Done", b.String(), "up/down choose · Enter runs · q or Ctrl-C returns to the shell", m.width)
}

func (m model) resultActions() []string {
	if m.runErr != nil {
		return []string{"Return to shell"}
	}
	return []string{"Reboot", "Return to shell"}
}

func (m model) updateResult(msg tea.Msg) (tea.Model, tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	actions := m.resultActions()
	switch keyMsg.String() {
	case "up", "k":
		m.pick = (m.pick - 1 + len(actions)) % len(actions)
	case "down", "j":
		m.pick = (m.pick + 1) % len(actions)
	case "enter":
		if actions[m.pick] == "Reboot" {
			m.phase = phaseRunning
			return m, m.exec("reboot", "reboot")
		}
		return m, m.quit(m.exitCode, m.resultText())
	}
	return m, nil
}

func (m model) updateReview(msg tea.Msg) (tea.Model, tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	if keyMsg.String() == "enter" {
		return m.startRun()
	}
	return m, nil
}

// startRun writes the answers for the engine and starts it on its own
// goroutine, listening for its progress at the same time. The answers file is
// removed when the run is over, however it ended (see engineDone).
func (m model) startRun() (tea.Model, tea.Cmd) {
	if err := os.MkdirAll(m.paths.StateDir, 0o700); err != nil {
		m.runErr = fmt.Errorf("creating %s: %w", m.paths.StateDir, err)
		m.phase = phaseResult
		return m, nil
	}
	_ = os.Chmod(m.paths.StateDir, 0o700)
	if err := answers.Write(m.opts.AnswersFile, m.v.ans); err != nil {
		m.runErr = fmt.Errorf("writing the answers: %w", err)
		m.phase = phaseResult
		return m, nil
	}
	m.phase, m.form, m.pick = phaseRunning, nil, 0
	m.progress, m.console = stepList{}, newConsole()
	var cmd tea.Cmd
	m, cmd = m.startEngine()
	return m, tea.Batch(cmd, m.listen())
}

// engineDone is the end of the install, successful or not.
func (m model) engineDone(msg engineDoneMsg) (tea.Model, tea.Cmd) {
	// Whatever happened, the answers file goes now: it holds secrets.
	os.Remove(m.opts.AnswersFile)
	m.runErr, m.exitCode, m.note = msg.err, engine.ExitCode(msg.err), ""
	m.cancelRun = nil
	m.phase, m.pick = phaseResult, 0
	return m, nil
}

// execDone handles the end of a command that ran on the terminal.
func (m model) execDone(msg execMsg) (tea.Model, tea.Cmd) {
	switch msg.kind {
	case "reboot":
		// `reboot` only returns when it failed; say so and stay.
		m.note = fmt.Sprintf("The machine did not reboot (%v). Return to the shell and run `reboot` yourself.", msg.err)
		m.phase, m.pick = phaseResult, len(m.resultActions())-1
	}
	return m, nil
}

// resultText is what stays on the screen after the UI is gone.
func (m model) resultText() string {
	if m.runErr != nil {
		return "\nThe install did not finish: " + m.runErr.Error() + "\nThe full log is " + m.paths.LogFile + ".\n"
	}
	return "\n" + engine.Receipt(m.v.ans.Host, m.host())
}
