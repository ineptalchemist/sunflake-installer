package tui

import (
	"strings"
	"testing"
	"time"

	"sunflake/installer/internal/engine"
)

// TestEngineRunsOffTheUIGoroutine holds the engine (the fake never returns
// until released) and checks that the UI keeps going: the model reaches the
// running screen, draws the engine's output, and takes keys, all while the
// engine is still inside its call. That is only possible because the engine
// runs on a goroutine of its own.
func TestEngineRunsOffTheUIGoroutine(t *testing.T) {
	m, _, eng := readyWith(t)
	m = toReview(t, m)
	m = drive(m, key("enter"))
	if m.phase != phaseRunning {
		t.Fatalf("phase %d", m.phase)
	}
	if len(eng.calls) != 1 {
		t.Fatalf("the engine was started %d times", len(eng.calls))
	}
	if got := eng.calls[0].AnswersPath; got != m.opts.AnswersFile {
		t.Errorf("the engine got answers %q, want %q", got, m.opts.AnswersFile)
	}
	if eng.calls[0].Table != m.opts.Table {
		t.Error("the engine did not get the host table")
	}
	if eng.calls[0].Stdout == nil {
		t.Fatal("the engine got no writer for its output")
	}

	// The engine's output is in the console, and the running screen shows it.
	waitFor(t, func() bool { return strings.Contains(m.console.String(), "disko") })
	m = drive(m, tickMsg{})
	view := m.View()
	if !strings.Contains(plain(view), "$ disko --mode destroy,format,mount") {
		t.Errorf("the running screen does not show the engine's output:\n%s", view)
	}
	if strings.Contains(view, "Every step finished") {
		t.Error("a running engine is reported as finished")
	}
	// Keys do not leave the running screen.
	m = drive(m, key("esc"), key("q"))
	if m.phase != phaseRunning {
		t.Error("a key during the run changed the screen")
	}
	// Ctrl-C cancels the engine's context: the engine sees it and stops,
	// and the UI stays until it reports back.
	next, _ := m.Update(key("ctrl+c"))
	m = next.(model)
	if m.phase != phaseRunning {
		t.Error("Ctrl-C during the run changed the screen")
	}
	select {
	case <-eng.started:
		t.Error("the engine's context was not cancelled")
	default:
	}

	// Release the engine; the abandoned wait in drive takes the result, which
	// this test does not assert on (drive drops commands that block).
	eng.release <- nil
}

// TestRunToResult is the whole run path with an engine that finishes at once:
// Enter on the review, the engine, the result screen with the exit status.
func TestRunToResult(t *testing.T) {
	m, _, eng := readyWith(t)
	eng.hold = false
	m = toReview(t, m)
	m = drive(m, key("enter"))
	if m.phase != phaseResult || m.exitCode != 0 {
		t.Fatalf("a successful run ended on phase %d, exit %d", m.phase, m.exitCode)
	}
	if !strings.Contains(m.View(), "The install finished") {
		t.Errorf("the result screen does not say it finished:\n%s", m.View())
	}
}

// TestRunToFailure is the same path with a refused engine: exit 2, the reason
// on the screen, and no reboot on offer.
func TestRunToFailure(t *testing.T) {
	m, _, eng := readyWith(t)
	eng.hold = false
	eng.err = &engine.RefusedError{Reasons: []string{"no disk chosen"}}
	m = toReview(t, m)
	m = drive(m, key("enter"))
	if m.phase != phaseResult || m.exitCode != 2 {
		t.Fatalf("a refused run ended on phase %d, exit %d", m.phase, m.exitCode)
	}
	view := m.View()
	if !strings.Contains(view, "no disk chosen") || strings.Contains(view, "> Reboot") {
		t.Errorf("the failure screen is wrong:\n%s", view)
	}
}

// waitFor waits until cond holds, for up to a second.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}
