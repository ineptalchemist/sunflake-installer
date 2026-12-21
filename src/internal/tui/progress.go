package tui

import "sunflake/installer/internal/engine"

// Progress is one install step's transition, as the running screen shows it.
//
// It mirrors the frozen engine.Event contract (Index, Total, Title, Kind) with
// State in place of Kind, so the TUI compiles and is tested without depending
// on the engine's live struct. adaptProgress is the single adapter between
// the two; it is the only place that reads engine.Event.
type Progress struct {
	Index int    // 0-based step index
	Total int    // number of steps
	Title string // the step's one-line description
	State string // "start", "done" or "fail"
}

// The values of Progress.State.
const (
	StateStart = "start"
	StateDone  = "done"
	StateFail  = "fail"
)

// adaptProgress is the one adapter between the engine's live event and the
// UI's own type, so the UI never depends on the engine's struct layout.
func adaptProgress(ev engine.Event) Progress {
	return Progress{Index: ev.Index, Total: ev.Total, Title: ev.Title, State: ev.Kind}
}

// stepState is what the running screen remembers about one step.
type stepState int

const (
	stepPending stepState = iota
	stepRunning
	stepDone
	stepFailed
)

// apply records a Progress in the step list. A step index outside the list
// (an engine with a different plan) grows it, so nothing is ever dropped.
func (s *stepList) apply(p Progress) {
	if p.Index < 0 {
		return
	}
	for len(s.steps) <= p.Index {
		s.steps = append(s.steps, step{state: stepPending})
	}
	st := &s.steps[p.Index]
	if p.Title != "" {
		st.title = p.Title
	}
	switch p.State {
	case StateStart:
		st.state = stepRunning
	case StateDone:
		st.state = stepDone
	case StateFail:
		st.state = stepFailed
	}
	if p.Total > s.total {
		s.total = p.Total
	}
	// The engine knows the whole plan from its first event: show every step
	// from the start, pending ones included, so the list does not grow under
	// the reader.
	for len(s.steps) < s.total {
		s.steps = append(s.steps, step{state: stepPending})
	}
}

// step is one line of the running screen's list.
type step struct {
	title string
	state stepState
}

// stepList is the running screen's list of steps.
type stepList struct {
	steps []step
	total int
}

// done reports whether the run reached a final state, and whether a step
// failed. A failure ends the run: the steps after it stay pending, but
// nothing more will happen.
func (s stepList) done() (finished, failed bool) {
	if len(s.steps) == 0 {
		return false, false
	}
	finished = true
	for _, st := range s.steps {
		switch st.state {
		case stepFailed:
			failed = true
		case stepRunning, stepPending:
			finished = false
		}
	}
	return finished || failed, failed
}
