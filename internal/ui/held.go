package ui

import (
	"errors"

	"github.com/Dardrai/airpods-gui/core/dongle"
	"github.com/Dardrai/airpods-gui/internal/i18n"
	"github.com/Dardrai/airpods-gui/internal/tray"
)

// heldReadTicks is how often a visible window asks again whether a charge is held.
const heldReadTicks = 15

// heldCharge is why the AirPods hold a charge back. The status report only says that a battery
// is not charging; the reason is in the AirPods' own battery report, which takes a request.
type heldCharge struct {
	// states are the raw battery states, in the order of the tray's battery components.
	states     [3]byte
	generation uint32
	serial     string
	reading    bool
	// refused is set once this dongle's firmware turned out to be too old for the request.
	refused bool
}

// followHeld forgets the states when the connection they belong to ends.
func (w *Window) followHeld() {
	st := w.state
	if !st.Present || st.Serial != w.held.serial {
		w.held.serial, w.held.refused = st.Serial, false
	}
	if !st.Connected() || st.Status.Generation != w.held.generation {
		w.held.generation, w.held.states = st.Status.Generation, [3]byte{}
	}
}

// ReadHeldCharge reads the AirPods' own battery report once. shown, which may be nil, runs when
// there is something new to show. A failure is not worth a message: the levels are there anyway.
func (w *Window) ReadHeldCharge(shown func()) {
	if w.held.reading || w.held.refused || !w.state.Ready() || !w.state.Status.Has(dongle.CapTypedRPC) {
		return
	}
	w.held.reading = true
	generation := w.state.Status.Generation
	var state dongle.BatteryState
	w.owner.Submit(func(c *dongle.Client) (err error) {
		state, err = c.BatteryState()
		return err
	}, func(err error) {
		w.do(func() {
			w.held.reading = false
			if err != nil {
				w.held.refused = errors.As(err, new(*dongle.Unsupported))
				return
			}
			states := [3]byte{state.Left.RawStatus, state.Right.RawStatus, state.Case.RawStatus}
			if generation != w.held.generation || states == w.held.states {
				return
			}
			w.held.states = states
			w.showHeader()
			if shown != nil {
				shown()
			}
		})
	})
}

// heldNote words a held charge, empty when the battery is not held.
func heldNote(state byte) string {
	switch state {
	case dongle.BatteryHeldAtLimit:
		return i18n.T("page.heldLimit")
	case dongle.BatteryHeldByOptimizedPlan:
		return i18n.T("page.heldOptimized")
	}
	return ""
}

// withHeld puts the reason on a battery that has a level and is not charging.
func (next reading) withHeld(r tray.Reading, state byte) reading {
	if note := heldNote(state); note != "" && r.Known && !r.Charging {
		next.note = note
	}
	return next
}
