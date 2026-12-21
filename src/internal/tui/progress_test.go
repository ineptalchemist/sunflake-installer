package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestStepList(t *testing.T) {
	var list stepList
	if finished, failed := list.done(); finished || failed {
		t.Error("an empty list is done")
	}
	list.apply(Progress{Index: 0, Total: 3, Title: "Network", State: StateStart})
	if finished, _ := list.done(); finished {
		t.Error("a running step counts as done")
	}
	list.apply(Progress{Index: 0, Total: 3, State: StateDone})
	list.apply(Progress{Index: 1, Total: 3, Title: "Partition", State: StateStart})
	if list.steps[0].state != stepDone || list.steps[0].title != "Network" {
		t.Errorf("step 0 = %+v", list.steps[0])
	}
	if finished, _ := list.done(); finished {
		t.Error("step 1 is still running but the list is done")
	}
	list.apply(Progress{Index: 1, Total: 3, State: StateFail})
	if finished, failed := list.done(); !finished || !failed {
		t.Errorf("after a failure: finished %t, failed %t", finished, failed)
	}
	// A total larger than anything seen so far pads the list to it.
	list.apply(Progress{Index: 4, Total: 9, Title: "Verify", State: StateStart})
	if list.total != 9 || len(list.steps) != 9 {
		t.Errorf("total %d, %d steps", list.total, len(list.steps))
	}
	if list.steps[2].title != "" || list.steps[2].state != stepPending {
		t.Errorf("the gap between events was not padded: %+v", list.steps[2])
	}
	if list.steps[4].title != "Verify" || list.steps[4].state != stepRunning {
		t.Errorf("the event after the gap did not land: %+v", list.steps[4])
	}
	// Nonsense is ignored, not panicked on.
	list.apply(Progress{Index: -1, State: StateDone})
	list.apply(Progress{Index: 0, State: "sideways"})
	if list.steps[0].state != stepDone {
		t.Error("an unknown state overwrote a known one")
	}
}

func TestRunningScreen(t *testing.T) {
	m, _ := ready(t)
	m = toReview(t, m)
	m = drive(m, key("enter"))
	if m.phase != phaseRunning {
		t.Fatalf("phase %d", m.phase)
	}
	if !strings.Contains(m.View(), "Starting the engine") {
		t.Errorf("the running screen before any event:\n%s", m.View())
	}

	// The events arrive as messages, as Bubble Tea delivers them.
	m = drive(m, progressMsg(Progress{Index: 0, Total: 3, Title: "Network", State: StateStart}))
	view := m.View()
	for _, want := range []string{">> [1/3] Network", "[ ] [2/3]", "step 2"} {
		if !strings.Contains(view, want) {
			t.Errorf("the running screen is missing %q:\n%s", want, view)
		}
	}
	m = drive(m,
		progressMsg(Progress{Index: 0, Total: 3, State: StateDone}),
		progressMsg(Progress{Index: 1, Total: 3, Title: "Partition", State: StateStart}),
		progressMsg(Progress{Index: 1, Total: 3, State: StateFail}),
	)
	view = m.View()
	for _, want := range []string{"[ok] [1/3] Network", "[!!] [2/3] Partition"} {
		if !strings.Contains(view, want) {
			t.Errorf("the running screen is missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Every step finished") {
		t.Error("a failed run says every step finished")
	}
	// Esc and q do nothing while the engine runs: it owns the terminal.
	m = drive(m, key("esc"), key("q"))
	if m.phase != phaseRunning {
		t.Errorf("a key during the run changed the phase to %d", m.phase)
	}
}

func TestRunningScreenAllDone(t *testing.T) {
	m, _ := ready(t)
	m = toReview(t, m)
	m = drive(m, key("enter"))
	m = drive(m,
		progressMsg(Progress{Index: 0, Total: 2, Title: "Network", State: StateStart}),
		progressMsg(Progress{Index: 0, Total: 2, State: StateDone}),
		progressMsg(Progress{Index: 1, Total: 2, Title: "Verify", State: StateStart}),
		progressMsg(Progress{Index: 1, Total: 2, State: StateDone}),
	)
	if !strings.Contains(m.View(), "Every step finished") {
		t.Errorf("all steps done, but the screen does not say so:\n%s", m.View())
	}
}

// TestProgressFromTheChannel is the plumbing with a real channel: an event
// sent on the engine's side becomes a progressMsg, one at a time.
func TestProgressFromTheChannel(t *testing.T) {
	m, _ := newTestModel(t)
	ch := make(chan Progress, 1)
	m.opts.Progress = ch

	// One listener waits on the channel; it runs beside the send, as Bubble
	// Tea runs commands beside the engine.
	listenFor := func() <-chan tea.Msg {
		cmd := m.listen()
		if cmd == nil {
			t.Fatal("listen returned no command with a channel")
		}
		done := make(chan tea.Msg, 1)
		go func() { done <- cmd() }()
		return done
	}

	waiting := listenFor()
	ch <- Progress{Index: 0, Total: 1, Title: "Network", State: StateStart}
	first := <-waiting
	msg, ok := first.(progressMsg)
	if !ok || msg.Title != "Network" || msg.State != StateStart {
		t.Fatalf("first message = %#v", first)
	}
	// The update applies it. It is called directly: drive would start the
	// next listener and abandon it after its short timeout, and that
	// abandoned goroutine would eat the next event.
	next, _ := m.Update(first)
	m = next.(model)
	if m.progress.steps[0].state != stepRunning {
		t.Errorf("the event did not land: %+v", m.progress.steps)
	}
	waiting = listenFor()
	ch <- Progress{Index: 0, Total: 1, State: StateDone}
	next, _ = m.Update(<-waiting)
	m = next.(model)
	if m.progress.steps[0].state != stepDone {
		t.Errorf("the second event did not land: %+v", m.progress.steps)
	}

	// No channel, no command: the running screen still works.
	plain, _ := newTestModel(t)
	if cmd := plain.listen(); cmd != nil {
		t.Error("listen returned a command without a channel")
	}
}
