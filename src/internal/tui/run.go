package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"sunflake/installer/internal/engine"
)

// RunEngine is how the UI runs the install: the engine's entry point, called
// on its own goroutine with the answers file the UI wrote and the output
// writer the running screen reads. It is a field of Options so a test can
// replace the engine entirely.
type RunEngine func(ctx context.Context, opts engine.Options) error

// runTick is how often the running screen looks at the engine's output. The
// output arrives on the engine's goroutine; the screen redraws on a tick
// rather than on every write, so a chatty step does not flood Bubble Tea.
const runTick = 100 * time.Millisecond

// engineOptions builds the engine's run: the answers file, the host table and
// the running screen's console, and its progress hook forwards each engine
// event to Options.Progress (see adaptProgress), buffered so the engine's
// goroutine never waits on the UI.
func (m model) engineOptions() engine.Options {
	return engine.Options{
		AnswersPath: m.opts.AnswersFile,
		Table:       m.opts.Table,
		Paths:       m.paths,
		Stdout:      m.console,
		Progress: func(ev engine.Event) {
			if m.opts.Progress == nil {
				return
			}
			select {
			case m.opts.Progress <- adaptProgress(ev):
			default: // the engine's goroutine must never wait on the UI
			}
		},
	}
}

// startEngine runs the engine on a goroutine of its own and returns the
// model (carrying the run's cancel) and the commands that watch it: one for
// its end, one for the redraw tick. The UI goroutine is never blocked by the
// engine.
func (m model) startEngine() (model, tea.Cmd) {
	run := m.opts.RunEngine
	if run == nil {
		run = engine.Run
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancelRun = cancel
	if m.opts.Progress == nil {
		m.opts.Progress = make(chan Progress, 64)
	}
	opts := m.engineOptions()
	finished := make(chan error, 1)
	go func() {
		finished <- run(ctx, opts)
		cancel()
	}()
	return m, tea.Batch(
		func() tea.Msg { return engineDoneMsg{err: <-finished} },
		tick(),
	)
}

// tick schedules the next look at the engine's output.
func tick() tea.Cmd {
	return tea.Tick(runTick, func(time.Time) tea.Msg { return tickMsg{} })
}

// engineDoneMsg is the engine's end: its error, nil on success.
type engineDoneMsg struct{ err error }

// tickMsg is the redraw tick while the engine runs.
type tickMsg struct{}
